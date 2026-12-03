package spawn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// The connector guard. A worker given an account connector starts without
// --strict-mcp-config, with an allowlist of its servers in its own
// settings (allowlist). Claude Code merges that list with every other
// settings scope's, loads some servers without any list, and admits every
// server whose address (or, for stdio, name) an entry matches, wherever it
// is defined. checkGuard refuses the connector whenever one of these would
// give the worker more than its servers, and whenever it cannot read or
// does not understand what it must check: it fails closed.
//
// What it cannot see offline, and the README says: the claude.ai account's
// own connectors and a kept plugin's servers at the same address as one of
// the worker's (or, for a plugin's stdio server, with the same name), and
// server-managed settings newer than their cached copy.

// managedSettingsDir is the folder of Claude Code's managed settings files.
var managedSettingsDir = func() string {
	if runtime.GOOS == "darwin" {
		return "/Library/Application Support/ClaudeCode"
	}
	return "/etc/claude-code"
}

// mdmPlists are the files of Claude Code's managed preferences (an MDM
// configuration profile, domain com.anthropic.claudecode): the machine's
// and the user's, on macOS only. When the user's name cannot be told, every
// user folder's, so that none is missed.
var mdmPlists = func() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	const dir, file = "/Library/Managed Preferences", "com.anthropic.claudecode.plist"
	out := []string{filepath.Join(dir, file)}
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	if name != "" && filepath.Base(name) == name {
		return append(out, filepath.Join(dir, name, file))
	}
	entries, _ := os.ReadDir(dir) // a folder that cannot be listed holds no profile qm could read either
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, filepath.Join(dir, e.Name(), file))
		}
	}
	return out
}

// plistJSON is a property list, the bytes the guard read, as JSON (plutil,
// fed on its standard input, so it never opens the path again, within
// plistDeadline): a value JSON cannot hold is an error, so the guard refuses
// rather than guesses.
var plistJSON = defaultPlistJSON

// plistDeadline bounds a conversion.
const plistDeadline = 10 * time.Second

func defaultPlistJSON(data []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), plistDeadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "--", "-")
	cmd.Stdin = bytes.NewReader(data)
	return cmd.Output()
}

// onWSL says whether qm runs on WSL, where Claude Code can also take
// managed settings and policy from Windows (its files and registry), which
// qm does not read.
var onWSL = func() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if os.Getenv("WSL_DISTRO_NAME") != "" || os.Getenv("WSL_INTEROP") != "" {
		return true
	}
	if _, err := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop"); err == nil {
		return true
	}
	b, _ := config.ReadRegular("/proc/sys/kernel/osrelease", 4096)
	return bytes.Contains(bytes.ToLower(b), []byte("microsoft"))
}

// checkGuard is the connector guard for a worker with servers, in cwd, of
// repository repo, started with the Claude Code folder configDir ("" for
// none set): nil when nothing qm can read would widen its allowlist.
func checkGuard(configDir, cwd, repo string, servers []route.MCPServer) error {
	if onWSL() {
		return errors.New("on WSL Claude Code can also take managed settings and policy from Windows, which qm cannot check, so it does not give a connector there")
	}
	if configDir != "" && !filepath.IsAbs(configDir) {
		return fmt.Errorf("%s %q is not an absolute path, so qm cannot tell which folder the worker would read", claudeConfigEnv, configDir)
	}
	claudeDir, stateFile, err := claudePaths(configDir)
	if err != nil {
		return err
	}
	dirs, err := guardDirs(cwd, repo)
	if err != nil {
		return err
	}
	if err := checkSettings(claudeDir, settingsScopes(cwd, repo)); err != nil {
		return err
	}
	if err := checkManagedMCP(); err != nil {
		return err
	}
	return checkOtherServers(stateFile, dirs, servers)
}

// claudePaths are Claude Code's folder and its state file for configDir:
// <configDir> and <configDir>/.claude.json, else ~/.claude and
// ~/.claude.json.
func claudePaths(configDir string) (dir, stateFile string, err error) {
	if configDir != "" {
		return configDir, filepath.Join(configDir, ".claude.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", fmt.Errorf("there is no home folder, so qm cannot find Claude Code's settings: %w", err)
	}
	return filepath.Join(home, ".claude"), filepath.Join(home, ".claude.json"), nil
}

// guardDirs are the project folders whose settings, local servers and
// .mcp.json the guard reads: projectDirs, and the root where Claude Code
// keeps the repository's local settings file, which in a linked worktree is
// the main checkout's. An error when cwd is in git but that root cannot be
// told (a submodule, a bare repository, a separate git folder).
func guardDirs(cwd, repo string) ([]string, error) {
	dirs := projectDirs(cwd, repo)
	main, inGit := claudecode.MainWorktree(cwd)
	switch {
	case inGit && main == "":
		return nil, errors.New("qm cannot tell where Claude Code keeps this repository's local settings (a submodule, a bare repository or a separate git folder), so it cannot check them")
	case main != "":
		for _, d := range spellingsOf(main) {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	return dirs, nil
}

// spellingsOf is p cleaned, and with symlinks resolved when that differs.
func spellingsOf(p string) []string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
		return []string{p, r}
	}
	return []string{p}
}

// projectDirs are the folders from cwd up to the repository's top repo, and
// the top itself; cwd alone when it is outside repo. Each path is taken as
// given and with symlinks resolved, as git gives the top resolved while cwd
// may be given through a link.
func projectDirs(cwd, repo string) []string {
	var out []string
	add := func(d string) {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	var tops []string
	if repo != "" {
		tops = spellingsOf(repo)
	}
	within := func(dir string) (string, bool) {
		for _, top := range tops {
			if rel, err := filepath.Rel(top, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return top, true
			}
		}
		return "", false
	}
	for _, start := range spellingsOf(cwd) {
		top, ok := within(start)
		for dir := start; ; dir = filepath.Dir(dir) {
			add(dir)
			if !ok || dir == top || filepath.Dir(dir) == dir {
				break
			}
		}
	}
	for _, top := range tops {
		add(top)
	}
	return out
}

// scopes are the folders whose project settings the guard reads: shared,
// those of .claude/settings.json (the worker's folder alone: Claude Code
// reads it from the session's working folder); local, those of
// .claude/settings.local.json (the worker's folder, where an older Claude
// Code left one, the repository's top and the main checkout's root).
type scopes struct{ shared, local []string }

// settingsScopes are the scopes of a worker in cwd of repository repo.
func settingsScopes(cwd, repo string) scopes {
	var sc scopes
	add := func(list *[]string, ds ...string) {
		for _, d := range ds {
			if !slices.Contains(*list, d) {
				*list = append(*list, d)
			}
		}
	}
	add(&sc.shared, spellingsOf(cwd)...)
	add(&sc.local, spellingsOf(cwd)...)
	if repo != "" {
		add(&sc.local, spellingsOf(repo)...)
	}
	if main, _ := claudecode.MainWorktree(cwd); main != "" {
		add(&sc.local, spellingsOf(main)...)
	}
	return sc
}

// settingsFile is a settings source the guard reads: its path, and whether
// it is a managed one (managed keys count there only).
type settingsFile struct {
	path    string
	managed bool
	plist   bool // an MDM profile, read through plistJSON
}

// checkSettings reads every settings source Claude Code merges for a session
// (the user's settings.json; the shared .claude/settings.json and the local
// settings.local.json of sc; the managed file, its drop-ins, the MDM
// profiles and the cached server-managed settings) and refuses one that
// sets an allowlist entry, gives servers that skip the allowlist, keeps only
// the managed allowlist, or cannot be read or understood. A missing file
// passes.
func checkSettings(claudeDir string, sc scopes) error {
	files := []settingsFile{{path: filepath.Join(claudeDir, "settings.json")}}
	for _, d := range sc.shared {
		files = append(files, settingsFile{path: filepath.Join(d, ".claude", "settings.json")})
	}
	for _, d := range sc.local {
		files = append(files, settingsFile{path: filepath.Join(d, ".claude", "settings.local.json")})
	}
	managed := managedSettingsDir()
	files = append(files, settingsFile{path: filepath.Join(managed, "managed-settings.json"), managed: true})
	dropIns := filepath.Join(managed, "managed-settings.d")
	entries, err := os.ReadDir(dropIns)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return unreadable(dropIns, err)
	default:
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				files = append(files, settingsFile{path: filepath.Join(dropIns, e.Name()), managed: true})
			}
		}
	}
	files = append(files, settingsFile{path: filepath.Join(claudeDir, "remote-settings.json"), managed: true})
	for _, p := range mdmPlists() {
		files = append(files, settingsFile{path: p, managed: true, plist: true})
	}
	for _, f := range files {
		b, err := readSettings(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return unreadable(f.path, err)
		}
		if err := checkSettingsBody(f, b); err != nil {
			return err
		}
	}
	return nil
}

// readSettings is the body of settings source f, as JSON.
func readSettings(f settingsFile) ([]byte, error) {
	if !f.plist {
		return config.ReadRegular(f.path, config.MaxReadFile)
	}
	raw, err := config.ReadRegular(f.path, config.MaxReadFile)
	if err != nil {
		return nil, err
	}
	b, err := plistJSON(raw)
	if err != nil {
		return nil, errors.New("it does not convert to JSON")
	}
	return b, nil
}

func unreadable(path string, err error) error {
	return fmt.Errorf("%s cannot be read (%v), so qm cannot tell whether it gives the worker other servers: make it readable", path, unwrapPath(err))
}

// checkSettingsBody checks the settings b of source f by their exact keys,
// as Claude Code reads them (a second spelling of a key is another key).
func checkSettingsBody(f settingsFile, b []byte) error {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil || m == nil {
		return fmt.Errorf("%s does not parse as settings (a JSON object), so qm cannot tell whether it gives the worker other servers: fix it", f.path)
	}
	if v, ok := m["allowedMcpServers"]; ok && !isNull(v) {
		var list []json.RawMessage
		if json.Unmarshal(v, &list) != nil {
			return fmt.Errorf("%s has an allowedMcpServers that is not a list, which qm does not understand: fix it", f.path)
		}
		if len(list) > 0 {
			return fmt.Errorf("%s sets allowedMcpServers, which Claude Code merges into the worker's allowlist, so the worker would get those servers too: remove that entry", f.path)
		}
	}
	if !f.managed {
		return nil
	}
	if v, ok := m["managedMcpServers"]; ok && !isNull(v) && !emptyCollection(v) {
		return fmt.Errorf("%s gives servers by managedMcpServers, which load without the worker's allowlist", f.path)
	}
	if v, ok := m["allowManagedMcpServersOnly"]; ok && !isNull(v) && string(bytes.TrimSpace(v)) != "false" {
		return fmt.Errorf("%s sets allowManagedMcpServersOnly, which drops the worker's own allowlist", f.path)
	}
	if v, ok := m["policyHelper"]; ok && !isNull(v) {
		return fmt.Errorf("%s sets policyHelper, whose settings qm cannot read ahead", f.path)
	}
	return nil
}

func isNull(v json.RawMessage) bool { return string(bytes.TrimSpace(v)) == "null" }

// emptyCollection says whether v is an empty list or object.
func emptyCollection(v json.RawMessage) bool {
	var list []json.RawMessage
	if json.Unmarshal(v, &list) == nil {
		return len(list) == 0
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(v, &obj) == nil && len(obj) == 0
}

// checkManagedMCP refuses a managed-mcp.json: its servers load without the
// worker's allowlist, or it takes control of every server.
func checkManagedMCP() error {
	p := filepath.Join(managedSettingsDir(), "managed-mcp.json")
	_, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return unreadable(p, err)
	}
	return fmt.Errorf("%s gives servers that load without the worker's allowlist", p)
}

// ownServer is one of the worker's servers as the guard compares another
// definition with it: a remote one by its address key, a stdio one by its
// name; def is its definition, canonical ("" for a connector, which has
// none a file can match).
type ownServer struct {
	label, name, address, def string
	stdio                     bool
}

// ownServers are the servers of the worker's servers.
func ownServers(servers []route.MCPServer) ([]ownServer, error) {
	var out []ownServer
	for _, s := range servers {
		if s.Connector != "" {
			k, ok := addressKey(s.Connector)
			if !ok {
				return nil, fmt.Errorf("connector %s has no address qm can compare", s.Name)
			}
			out = append(out, ownServer{label: s.Label(), address: k})
			continue
		}
		raw, err := config.ReadMCPServers(s.Config)
		if err != nil {
			return nil, fmt.Errorf("MCP server %s: %w", s.Label(), err)
		}
		for _, name := range slices.Sorted(maps.Keys(raw)) {
			d, err := config.CheckMCPDefinition(raw[name])
			if err != nil {
				return nil, fmt.Errorf("MCP server %s: server %q of its file %s: %v", s.Label(), name, s.Config, err)
			}
			o := ownServer{label: s.Label(), name: name, def: canonical(raw[name])}
			switch {
			case d.URL != "":
				k, ok := addressKey(d.URL)
				if !ok {
					return nil, fmt.Errorf("MCP server %s: server %q of its file %s has no address qm can compare", s.Label(), name, s.Config)
				}
				o.address = k
			case d.Command != "":
				o.stdio = true
			default:
				continue
			}
			out = append(out, o)
		}
	}
	return out, nil
}

// checkOtherServers refuses a server defined where Claude Code reads servers
// for a session in dirs (the user scope and each folder's local scope in the
// state file, each folder's .mcp.json) that the worker's allowlist would
// admit: at the address of one of its remote servers or connectors, or with
// the name of one of its stdio servers, unless it is the very same
// definition (as qm mcp add --from-claude copies it). A file that cannot be
// read or a definition qm does not understand refuses too. Nothing of a
// definition is ever quoted.
func checkOtherServers(stateFile string, dirs []string, servers []route.MCPServer) error {
	own, err := ownServers(servers)
	if err != nil {
		return err
	}
	b, err := config.ReadRegular(stateFile, config.MaxReadFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return unreadable(stateFile, err)
	default:
		var state map[string]json.RawMessage
		if json.Unmarshal(b, &state) != nil || state == nil {
			return fmt.Errorf("%s does not parse, so qm cannot tell which servers it defines: fix it", stateFile)
		}
		if err := checkServers(stateFile, "", state["mcpServers"], own); err != nil {
			return err
		}
		var projects map[string]json.RawMessage
		if v, ok := state["projects"]; ok && !isNull(v) && json.Unmarshal(v, &projects) != nil {
			return fmt.Errorf("%s has projects qm does not understand, so it cannot tell which servers they define", stateFile)
		}
		for _, d := range dirs {
			v, ok := projects[d]
			if !ok || isNull(v) {
				continue
			}
			var project map[string]json.RawMessage
			if json.Unmarshal(v, &project) != nil {
				return fmt.Errorf("%s has a project %s qm does not understand, so it cannot tell which servers it defines", stateFile, d)
			}
			if err := checkServers(stateFile, d, project["mcpServers"], own); err != nil {
				return err
			}
		}
	}
	for _, d := range dirs {
		p := filepath.Join(d, ".mcp.json")
		b, err := config.ReadRegular(p, config.MaxReadFile)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return unreadable(p, err)
		}
		var top map[string]json.RawMessage
		if json.Unmarshal(b, &top) != nil || top == nil {
			return fmt.Errorf("%s does not parse, so qm cannot tell which servers it defines: fix it", p)
		}
		if err := checkServers(p, "", top["mcpServers"], own); err != nil {
			return err
		}
	}
	return nil
}

// checkServers checks the mcpServers value v of file (of its project
// folder project, "" for none) against the worker's own servers.
func checkServers(file, project string, v json.RawMessage, own []ownServer) error {
	where := file
	if project != "" {
		where = file + " (project " + project + ")"
	}
	if v == nil || isNull(v) {
		return nil
	}
	var servers map[string]json.RawMessage
	if json.Unmarshal(v, &servers) != nil {
		return fmt.Errorf("%s has mcpServers qm does not understand (not an object), so it cannot tell which servers it defines", where)
	}
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		d, err := config.ParseMCPDefinition(servers[name])
		if err != nil {
			return fmt.Errorf("%s: qm does not understand server %q (%v), so it cannot tell whether the worker would get it", where, name, err)
		}
		def := canonical(servers[name])
		if i := strings.Index(d.URL, "$"); i >= 0 {
			// Claude Code expands a variable in an address; qm cannot tell
			// its value, so it compares the host before it, if there is one.
			if o, ok := variableHostOf(d.URL[:i], own); !ok {
				return fmt.Errorf("%s: server %q has an address with a variable, which Claude Code expands and qm cannot, %s, so qm cannot tell whether the worker would get it: write the address out there", where, name, o)
			}
			continue
		}
		var k string
		if d.URL != "" {
			var ok bool
			if k, ok = addressKey(d.URL); !ok {
				return fmt.Errorf("%s: server %q has an address qm cannot read, so it cannot tell whether the worker would get it", where, name)
			}
		}
		for _, o := range own {
			switch {
			case d.URL != "" && o.address == k && (o.def != def || o.name != name):
				return fmt.Errorf("%s defines server %q at the address of the worker's %s, so its allowlist would give the worker that server too, under that name: remove it there, or make it the same definition under the same name", where, name, o.label)
			case d.URL == "" && d.Command != "" && o.stdio && o.name == name && o.def != def:
				return fmt.Errorf("%s defines a stdio server named %q, as the worker's %s has, so its allowlist would give the worker that server too: remove or rename it there, or make it the same definition", where, name, o.label)
			}
		}
	}
	return nil
}

// variableHostOf says whether prefix, the part of an address before a
// variable, names a host none of own's servers has (ok), so the address
// cannot be one of them whatever the variable holds; else why not, for the
// refusal.
func variableHostOf(prefix string, own []ownServer) (string, bool) {
	scheme, rest, found := strings.Cut(prefix, "://")
	host, _, slash := strings.Cut(rest, "/")
	if !found || !slash || host == "" {
		return "in its host", false
	}
	k, ok := addressKey(scheme + "://" + host + "/")
	if !ok {
		return "in its host", false
	}
	for _, o := range own {
		if o.address != "" && (o.address == k || strings.HasPrefix(o.address, k+"/")) {
			return "at the host of the worker's " + o.label, false
		}
	}
	return "", true
}

// addressKey is a remote address as the guard compares addresses, so that
// every spelling an exact allowlist entry may match compares equal, as a
// URL normaliser reads it: scheme and host in lower case, the host without
// a final dot, the port written out, the path with escapes of plain
// characters decoded, a \ read as /, dot segments removed and without a
// final /, no user part, query or fragment.
func addressKey(address string) (string, bool) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return scheme + "://" + host + ":" + port + strings.TrimRight(normalPath(u.EscapedPath()), "/"), true
}

// normalPath is the escaped path p as a URL normaliser reads it: an escape
// of a plain character (letter, digit, - . _ ~) decoded, any other escape
// in upper case, a \ (escaped %5C) read as /, then dot segments removed.
func normalPath(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] == '%' && i+2 < len(p) && isHex(p[i+1]) && isHex(p[i+2]) {
			esc := strings.ToUpper(p[i+1 : i+3])
			c := unhex(esc[0])<<4 | unhex(esc[1])
			switch {
			case esc == "5C":
				b.WriteByte('/')
			case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '-', c == '.', c == '_', c == '~':
				b.WriteByte(c)
			default:
				b.WriteString("%" + esc)
			}
			i += 2
			continue
		}
		b.WriteByte(p[i])
	}
	var out []string
	segs := strings.Split(b.String(), "/")
	for i, seg := range segs {
		last := i == len(segs)-1
		switch seg {
		case ".":
			if last {
				out = append(out, "")
			}
		case "..":
			if len(out) > 1 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		default:
			out = append(out, seg)
		}
	}
	return strings.Join(out, "/")
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhex(c byte) byte {
	if c <= '9' {
		return c - '0'
	}
	return c - 'A' + 10
}

// canonical is the definition raw with its keys sorted and its spacing
// dropped, so that two spellings of one definition compare equal.
func canonical(raw json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return string(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}
