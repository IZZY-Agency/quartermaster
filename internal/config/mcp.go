package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MCPServer is one entry of the mcp catalogue: an MCP server a worker can be
// given with qm spawn worker --mcp NAME. Config is the .mcp.json file that
// defines it; Connector, instead, is the exact address of a claude.ai
// account connector (CheckConnector), which no file can give. Match are the
// texts that show a brief needs the server, matched as plain text with case
// ignored.
type MCPServer struct {
	Config    string   `json:"config,omitempty"`
	Connector string   `json:"connector,omitempty"`
	Match     []string `json:"match,omitempty"`
}

// MinMatch is the shortest pattern a catalogue entry may have, in
// characters: a shorter one matches almost any brief.
const MinMatch = 3

// MaxMatch is the longest, in characters: a pattern names a sign of a need,
// and stays far below the longest line a brief may have, so it can match.
const MaxMatch = 200

var mcpName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidMCPName says whether name can name a catalogue entry: lower-case
// letters, digits and hyphens, starting with a letter or a digit, at most 64.
func ValidMCPName(name string) bool { return mcpName.MatchString(name) }

// plainHost is a host name or address an allowlist pattern names exactly:
// no wildcard, an optional port.
var plainHost = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)

// RedactURL is an address as qm may print it: its scheme, host and path,
// never its user part, query or fragment, which may hold a secret; "" when
// it does not parse or has no host.
func RedactURL(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

// CheckAddress reports an address that is not exactly one server endpoint
// to an allowlist: http or https, a plain host (no *) and an optional port,
// a path other than /, and no *, user part, query or fragment. Claude Code
// matches a pattern with no path against every path of the host, and a *
// against anything; a user part or a query would copy a secret into the
// worker's settings. The error names the address by RedactURL only.
func CheckAddress(address string) error {
	u, err := url.Parse(address)
	shown := RedactURL(address)
	bad := func(why string) error {
		if shown == "" {
			return errors.New("is not an exact address: " + why)
		}
		return fmt.Errorf("%s is not an exact address: %s", shown, why)
	}
	switch {
	case err != nil || u.Host == "" || u.Opaque != "":
		shown = ""
		return bad("not http:// or https:// with a host")
	case u.Scheme != "http" && u.Scheme != "https":
		return bad("not http:// or https://")
	case u.User != nil:
		return bad("a user part, which would copy a secret into the worker's settings")
	case !plainHost.MatchString(u.Host):
		return bad("its host is not a plain host name with an optional port")
	case u.RawQuery != "" || u.ForceQuery:
		return bad("a query, which would copy what it holds into the worker's settings")
	case u.Fragment != "" || strings.Contains(address, "#"):
		return bad("a fragment")
	case strings.Contains(address, "*"):
		return bad("a *, which matches other servers too")
	case u.Path == "" || u.Path == "/":
		return bad("no path, and an address with none matches every path of the host")
	case !canonicalPath(u.EscapedPath()):
		return bad("a path a URL normaliser would rewrite (a . or .. segment, an empty segment, a %-escape or a character that needs one), which Claude Code may match as a wider address")
	case strings.ContainsFunc(address, unicode.IsSpace):
		return bad("a space")
	}
	return nil
}

// canonicalPath says whether the escaped path p is one no URL normaliser
// rewrites: segments of characters that need no escape, none of them "."
// or "..", none empty but the last (a final /).
func canonicalPath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "%\\") {
		return false
	}
	segs := strings.Split(p[1:], "/")
	for i, seg := range segs {
		switch {
		case seg == "" && i < len(segs)-1, seg == ".", seg == "..":
			return false
		}
		for _, r := range seg {
			if !pathChar(r) {
				return false
			}
		}
	}
	return true
}

// pathChar is a character a URL path holds unescaped (RFC 3986 pchar,
// without the escape itself).
func pathChar(r rune) bool {
	switch {
	case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
		return true
	}
	return strings.ContainsRune("-._~!$&'()*+,;=:@", r)
}

// CheckConnector reports an address that cannot be a connector's: one that
// is not exact (CheckAddress).
func CheckConnector(address string) error {
	if err := CheckAddress(address); err != nil {
		return fmt.Errorf("connector %w", err)
	}
	return nil
}

// Check reports what is wrong with the entry: no file and no connector, or
// both; a file that is not an absolute path; a connector that is not an
// exact address; a pattern shorter than MinMatch or longer than MaxMatch.
// It does not read the file.
func (s MCPServer) Check() error {
	switch {
	case s.Config == "" && s.Connector == "":
		return errors.New("config is empty; set the path of the .mcp.json file that defines the server, or connector, the address of an account connector")
	case s.Config != "" && s.Connector != "":
		return errors.New("both config and connector are set; an entry is one or the other")
	case s.Config != "" && !filepath.IsAbs(s.Config):
		return fmt.Errorf("config %q is not an absolute path", s.Config)
	case s.Connector != "":
		if err := CheckConnector(s.Connector); err != nil {
			return err
		}
	}
	for i, m := range s.Match {
		switch n := utf8.RuneCountInString(strings.TrimSpace(m)); {
		case n < MinMatch:
			return fmt.Errorf("match[%d] has fewer than %d characters; a pattern that short matches almost any brief", i, MinMatch)
		case n > MaxMatch:
			return fmt.Errorf("match[%d] has more than %d characters; a pattern names a sign of a need, not a passage", i, MaxMatch)
		}
	}
	return nil
}

// CheckMCP checks every catalogue entry, in name order: each error names
// its entry.
func (c Config) CheckMCP() error {
	var bad []error
	for _, name := range slices.Sorted(maps.Keys(c.MCP)) {
		if !ValidMCPName(name) {
			bad = append(bad, fmt.Errorf("mcp[%q]: the name must be lower-case letters, digits and hyphens, starting with a letter or a digit, at most 64", name))
			continue
		}
		if err := c.MCP[name].Check(); err != nil {
			bad = append(bad, fmt.Errorf("mcp[%q]: %w", name, err))
		}
	}
	return errors.Join(bad...)
}

// ProjectMCPFile is the project_mcp file of the repository repo, cleaned:
// a relative one is resolved against repo, where its workers start; "" for
// none.
func (c Config) ProjectMCPFile(repo string) string {
	f := c.ProjectMCP[repo]
	switch {
	case f == "":
		return ""
	case !filepath.IsAbs(f):
		return filepath.Join(repo, f)
	}
	return filepath.Clean(f)
}

// MCPFiles are the MCP config files the config names, sorted, each once:
// the project_mcp files (ProjectMCPFile) and the catalogue's.
func (c Config) MCPFiles() []string {
	var out []string
	for repo := range c.ProjectMCP {
		if f := c.ProjectMCPFile(repo); f != "" {
			out = append(out, f)
		}
	}
	for _, s := range c.MCP {
		if s.Config != "" {
			out = append(out, filepath.Clean(s.Config))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// MCPNames are the catalogue's names, sorted.
func (c Config) MCPNames() []string { return slices.Sorted(maps.Keys(c.MCP)) }

// MCPDefinition is what qm reads of one server in an MCP config file: its
// type and address (URL for a remote server, Command and Args for a stdio
// one), never its headers or environment, which may hold a secret.
type MCPDefinition struct {
	Type    string   `json:"type"`
	URL     string   `json:"url"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// ParseMCPDefinition reads one server's definition by its exact keys, as
// Claude Code does (Go's own decoding would take "URL" for "url"). It is an
// error when the definition is not an object or a key it reads has a value
// of another kind; the error never quotes the definition.
func ParseMCPDefinition(raw json.RawMessage) (MCPDefinition, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return MCPDefinition{}, errors.New("not an object")
	}
	var d MCPDefinition
	for key, dst := range map[string]any{"type": &d.Type, "url": &d.URL, "command": &d.Command, "args": &d.Args} {
		if v, ok := m[key]; ok && string(v) != "null" {
			if json.Unmarshal(v, dst) != nil {
				return MCPDefinition{}, fmt.Errorf("its %s is not what Claude Code reads there", key)
			}
		}
	}
	return d, nil
}

// Check reports a definition Claude Code cannot load from a file: a stdio
// server (no type, or "stdio") with no command, a remote one (http,
// streamable-http, sse or ws) with no url, or another type. It never quotes
// the definition.
func (d MCPDefinition) Check() error {
	switch d.Type {
	case "", "stdio":
		if d.Command == "" && d.URL != "" && d.Type == "" {
			return errors.New("a url but no type; Claude Code reads it as a stdio server: add \"type\": \"http\" (or sse or ws)")
		}
		if d.Command == "" {
			return errors.New("a stdio server with no command")
		}
	case "http", "streamable-http", "sse", "ws":
		if d.URL == "" {
			return fmt.Errorf("a %s server with no url", d.Type)
		}
		schemes := []string{"http", "https"}
		if d.Type == "ws" {
			schemes = []string{"ws", "wss"}
		}
		// An address with a ${VAR} is Claude Code's to expand: taken as
		// written. Any other $ is a literal character, checked like the rest.
		if !strings.Contains(d.URL, "${") {
			u, err := url.Parse(d.URL)
			if err != nil || u.Hostname() == "" || !slices.Contains(schemes, strings.ToLower(u.Scheme)) {
				return fmt.Errorf("its url is not a valid %s or %s address", schemes[0], schemes[1])
			}
		}
	default:
		return errors.New("its type is not one Claude Code loads from a file (stdio, http, streamable-http, sse or ws)")
	}
	return nil
}

// CheckMCPDefinition reads one server's definition (ParseMCPDefinition) and
// checks that Claude Code can load it from a file (MCPDefinition.Check): the
// one check of a server qm imports, plans or restores. The error never
// quotes the definition; the caller names the server.
func CheckMCPDefinition(raw json.RawMessage) (MCPDefinition, error) {
	d, err := ParseMCPDefinition(raw)
	if err == nil {
		err = d.Check()
	}
	if err != nil {
		return MCPDefinition{}, err
	}
	return d, nil
}

// ReservedMCPNames are the server names Claude Code keeps for its built-in
// servers: it skips a configured server with one of them.
var ReservedMCPNames = []string{"workspace", "claude-in-chrome", "computer-use", "Claude Preview", "Claude Browser"}

// CheckMCPName reports a server name Claude Code skips (ReservedMCPNames).
func CheckMCPName(name string) error {
	if slices.Contains(ReservedMCPNames, name) {
		return errors.New("a name Claude Code reserves for a built-in server, so it would skip it: rename it")
	}
	return nil
}

// ReadMCPServers reads the servers of the MCP config file path, by name,
// each its definition as written (with its headers and environment: never
// print one). It is an error when the file cannot be read, is not JSON with
// mcpServers (that exact key), or defines no server; the error names the
// file and never quotes it.
func ReadMCPServers(path string) (map[string]json.RawMessage, error) {
	b, err := ReadRegular(path, MaxReadFile)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("its file %s cannot be read: %w", path, err)
	}
	var top, servers map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil || top == nil {
		return nil, fmt.Errorf("its file %s is not an MCP config (JSON with mcpServers)", path)
	}
	if v, ok := top["mcpServers"]; ok && json.Unmarshal(v, &servers) != nil {
		return nil, fmt.Errorf("its file %s is not an MCP config (JSON with mcpServers)", path)
	}
	if len(servers) == 0 {
		return nil, fmt.Errorf("its file %s defines no server (no mcpServers entry)", path)
	}
	return servers, nil
}

// ReadMCPFile reads the servers of the MCP config file path, by name
// (ReadMCPServers, then CheckMCPDefinition); a server that does
// not parse, or that Claude Code could not load, is an error naming it,
// never quoting it.
func ReadMCPFile(path string) (map[string]MCPDefinition, error) {
	raw, err := ReadMCPServers(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]MCPDefinition, len(raw))
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		d, err := CheckMCPDefinition(raw[name])
		if err == nil {
			err = CheckMCPName(name)
		}
		if err != nil {
			return nil, fmt.Errorf("its file %s: server %q: %v", path, name, err)
		}
		out[name] = d
	}
	return out, nil
}
