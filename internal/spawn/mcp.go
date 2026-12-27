package spawn

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/reviewin"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// MCPRequest is what a spawn asks for: the catalogue names it gives the
// worker (--mcp) and the ones it says the worker does not need although the
// brief matches them (--without-mcp).
type MCPRequest struct {
	Given, Without []string
}

// MCPPlan is the MCP servers of a worker: the repository's project_mcp file
// first, then the given catalogue servers in order; Allow, only when one of
// them is an account connector, the allowlist the worker starts with, and
// ConfigDir the Claude Code folder the guard checked, which the launch binds
// (qm's CLAUDE_CONFIG_DIR made absolute, "" when it is unset).
type MCPPlan struct {
	Servers   []route.MCPServer
	Allow     []route.MCPAllow
	ConfigDir string
}

// ErrMCPNeeded: the brief matches a catalogue server the spawn neither gave
// nor waived.
var ErrMCPNeeded = errors.New("the brief needs an MCP server it was not given")

// ErrMCPGuard: a connector cannot be given: a settings file Claude Code
// reads would widen the worker's allowlist, another server would match it,
// or qm cannot read or understand what it must check (mcpguard.go).
var ErrMCPGuard = errors.New("connector refused")

// PlanMCP is the MCP servers of a worker in repo, started in cwd, with the
// brief: the names in req checked against cfg's catalogue (an unknown name
// is bad input); the spawn check, which refuses (ErrMCPNeeded) when the
// brief matches a server neither given nor waived; each file read, the
// repository's project_mcp file too (a missing, unreadable or empty one is
// said by the server's name); and for a connector the allowlist and the
// guard (ErrMCPGuard). It stores nothing: the same request gets the same
// answer.
func PlanMCP(cfg config.Config, repo, cwd string, brief []byte, req MCPRequest) (MCPPlan, error) {
	given, err := catalogueNames(cfg, "--mcp", req.Given)
	if err != nil {
		return MCPPlan{}, err
	}
	without, err := catalogueNames(cfg, "--without-mcp", req.Without)
	if err != nil {
		return MCPPlan{}, err
	}
	for _, n := range given {
		if slices.Contains(without, n) {
			return MCPPlan{}, fmt.Errorf("%w: %s is both given (--mcp) and waived (--without-mcp)", ErrInput, n)
		}
	}
	at := configRepo(repo)
	project := cfg.ProjectMCPFile(at)
	if err := checkBrief(cfg, brief, given, without, project); err != nil {
		return MCPPlan{}, err
	}

	var p MCPPlan
	if project != "" {
		rev, err := fileRev(project)
		if err != nil {
			return MCPPlan{}, fmt.Errorf("MCP servers: the project_mcp file of %s: %w", at, err)
		}
		p.Servers = append(p.Servers, route.MCPServer{Config: project, Rev: rev})
	}
	connectors := false
	for _, n := range given {
		e := cfg.MCP[n]
		s := route.MCPServer{Name: n, Config: e.Config, Connector: e.Connector}
		if s.Config != "" {
			// Cleaned, as the launch guard reads it again (RestoreMCP).
			s.Config = filepath.Clean(s.Config)
			if s.Rev, err = fileRev(s.Config); err != nil {
				return MCPPlan{}, fmt.Errorf("MCP server %s: %w", n, err)
			}
		} else {
			connectors = true
		}
		p.Servers = append(p.Servers, s)
	}
	if !connectors {
		return p, nil
	}
	refuse := func(err error) error {
		return mcpGuard(fmt.Sprintf("%s: %v, or spawn without %s.", connectorList(p.Servers), err, connectorFlags(p.Servers)))
	}
	if p.ConfigDir, err = workerConfigDir(); err != nil {
		return MCPPlan{}, refuse(err)
	}
	if p.Allow, err = allowlist(p.Servers); err != nil {
		return MCPPlan{}, refuse(err)
	}
	if err := checkGuard(p.ConfigDir, cwd, repo, p.Servers); err != nil {
		return MCPPlan{}, refuse(err)
	}
	return p, nil
}

// workerConfigDir is the Claude Code folder a connector worker is bound to:
// qm's CLAUDE_CONFIG_DIR made absolute, as the guard reads it; "" when it
// is unset (the worker then starts with it unset, ~/.claude).
func workerConfigDir() (string, error) {
	d := os.Getenv(claudeConfigEnv)
	if d == "" {
		return "", nil
	}
	return filepath.Abs(d)
}

// claudeConfigEnv is the variable that moves Claude Code's folder.
const claudeConfigEnv = "CLAUDE_CONFIG_DIR"

// catalogueNames checks names (the values of flag) against the catalogue
// and drops repeats, keeping the order.
func catalogueNames(cfg config.Config, flag string, names []string) ([]string, error) {
	var out []string
	for _, n := range names {
		if _, ok := cfg.MCP[n]; !ok {
			have := "the catalogue is empty: qm mcp add NAME adds one"
			if len(cfg.MCP) > 0 {
				have = "it has " + strings.Join(cfg.MCPNames(), ", ")
			}
			return nil, fmt.Errorf("%w: %s %q is not in the config's mcp catalogue (qm mcp list); %s", ErrInput, flag, n, have)
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// checkBrief is the spawn check: each catalogue server the brief matches
// (a pattern found as plain text, case ignored) must be given or waived; a
// server whose file is the repository's project_mcp file (project, as
// ProjectMCPFile gives it; compared cleaned) is in the worker anyway. One
// sentence per server that is neither.
func checkBrief(cfg config.Config, brief []byte, given, without []string, project string) error {
	text := strings.ToLower(string(brief))
	var bad []string
	for _, n := range cfg.MCPNames() {
		e := cfg.MCP[n]
		if slices.Contains(given, n) || slices.Contains(without, n) || (project != "" && e.Config != "" && filepath.Clean(e.Config) == project) {
			continue
		}
		for _, m := range e.Match {
			if pat := strings.TrimSpace(m); pat != "" && strings.Contains(text, strings.ToLower(pat)) {
				bad = append(bad, fmt.Sprintf("The brief mentions %q, a pattern of MCP server %s: add --mcp %s, or --without-mcp %s if this worker does not need it.", pat, n, n, n))
				break
			}
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return mcpNeeded(strings.Join(bad, " "))
}

// mcpNeeded is the spawn check's refusal: its sentences alone, and
// ErrMCPNeeded to errors.Is.
type mcpNeeded string

func (e mcpNeeded) Error() string        { return string(e) }
func (e mcpNeeded) Is(target error) bool { return target == ErrMCPNeeded }

// mcpGuard is the connector guard's refusal: its sentence alone, and
// ErrMCPGuard to errors.Is.
type mcpGuard string

func (e mcpGuard) Error() string        { return string(e) }
func (e mcpGuard) Is(target error) bool { return target == ErrMCPGuard }

// fileServers reads the MCP config file path (config.ReadMCPFile).
func fileServers(path string) (map[string]config.MCPDefinition, error) {
	return config.ReadMCPFile(path)
}

// fileRev is the identity of the servers the MCP config file path defines
// (route.MCPServer.Rev): a hash of each server's name, transport (an alias
// as Claude Code reads it) and endpoint (an address as addressKey compares
// it, a command and its arguments), so that a file rewritten in another
// spelling keeps it and one that defines other servers does not. A header,
// an environment value and an address's query, where a secret is kept, are
// left out: changing one does not make it another server. It is an error
// when the file cannot be read or a server is not one Claude Code loads.
func fileRev(path string) (string, error) {
	f, err := fileServers(path)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, name := range slices.Sorted(maps.Keys(f)) {
		d := f[name]
		transport := d.Type
		switch transport {
		case "":
			transport = "stdio"
		case "streamable-http":
			transport = "http"
		}
		address := ""
		if d.URL != "" {
			address = fileAddressID(d.URL)
		}
		if err := enc.Encode([]any{name, transport, address, d.Command, d.Args}); err != nil {
			return "", err
		}
	}
	return revVersion + "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// revVersion starts the identity fileRev gives. A digest without it is of
// an earlier spelling of the identity (an address's path was normalised):
// RestoreMCP takes such a record by its file's path and stamps it again, the
// launch guard takes none.
const revVersion = "v2:"

// RevCurrent says whether rev is an identity of the current version.
func RevCurrent(rev string) bool { return strings.HasPrefix(rev, revVersion) }

// fileAddressID is a file server's address as its identity keeps it: its
// query, fragment and user part dropped (a secret is kept there, and
// changing one does not make it another server); a literal address with
// its scheme and host in lower case and its port written out, its path
// exactly as written; an address qm cannot read (a ${VAR} template, which
// Claude Code expands) as written.
func fileAddressID(raw string) string {
	s := raw
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	scheme, rest, ok := strings.Cut(s, "://")
	path := ""
	if ok {
		auth, p, hasPath := strings.Cut(rest, "/")
		if i := strings.LastIndex(auth, "@"); i >= 0 {
			auth = auth[i+1:]
		}
		s = scheme + "://" + auth
		if hasPath {
			path = "/" + p
			s += path
		}
	}
	u, err := url.Parse(s)
	if strings.Contains(s, "${") || !ok || err != nil || u.Hostname() == "" {
		return "as written: " + s
	}
	k, ok := addressKey(u.Scheme + "://" + u.Host + "/")
	if !ok {
		return "as written: " + s
	}
	return strings.TrimSuffix(k, "/") + path
}

// unwrapPath drops the path from a file error: the caller names the file.
func unwrapPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// allowlist is the allowedMcpServers list of a worker with servers, in
// order, each once: each connector by its exact address; each server of
// each file by its exact address (remote, config.CheckAddress) or by its
// name (stdio). Claude Code matches a stdio server by name only while the
// list has no serverCommand entry, and a name admits no remote server while
// it has a serverUrl one (a connector's): so no command or argument, which
// may hold a secret, is ever copied into the list. A server none of these
// can name exactly is an error.
func allowlist(servers []route.MCPServer) ([]route.MCPAllow, error) {
	var out []route.MCPAllow
	add := func(a route.MCPAllow) {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	for _, s := range servers {
		if s.Connector != "" {
			add(route.MCPAllow{ServerURL: s.Connector})
			continue
		}
		f, err := fileServers(s.Config)
		if err != nil {
			return nil, fmt.Errorf("MCP server %s: %w", s.Label(), err)
		}
		for _, name := range slices.Sorted(maps.Keys(f)) {
			d := f[name]
			switch {
			case d.URL != "":
				if err := config.CheckAddress(d.URL); err != nil {
					return nil, fmt.Errorf("MCP server %s: server %q of its file %s cannot be allowed exactly: its address %v", s.Label(), name, s.Config, err)
				}
				add(route.MCPAllow{ServerURL: d.URL})
			case d.Command != "":
				if !allowName.MatchString(name) {
					return nil, fmt.Errorf("MCP server %s: server %q of its file %s has a name an allowlist cannot hold (letters, digits, - and _ only): rename it", s.Label(), name, s.Config)
				}
				add(route.MCPAllow{ServerName: name})
			default:
				return nil, fmt.Errorf("MCP server %s: server %q of its file %s has no url and no command, so it cannot be allowed next to a connector", s.Label(), name, s.Config)
			}
		}
	}
	return out, nil
}

// allowName is a name an allowedMcpServers serverName entry can hold.
var allowName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func connectorList(servers []route.MCPServer) string {
	var names []string
	for _, s := range servers {
		if s.Connector != "" {
			names = append(names, s.Name)
		}
	}
	if len(names) == 1 {
		return "connector " + names[0] + " cannot be given"
	}
	return "connectors " + strings.Join(names, ", ") + " cannot be given"
}

func connectorFlags(servers []route.MCPServer) string {
	var flags []string
	for _, s := range servers {
		if s.Connector != "" {
			flags = append(flags, "--mcp "+s.Name)
		}
	}
	return strings.Join(flags, " and ")
}

// Note is the plan as the decision line says it (MCPNote).
func (p MCPPlan) Note() string { return MCPNote(p.Servers, p.Allow) }

// MCPNote is a worker's MCP servers as its decision line says them: the
// servers by name, or none; with an allowlist, that the worker starts with
// one. It starts with MCPNotePrefix.
func MCPNote(servers []route.MCPServer, allow []route.MCPAllow) string {
	if len(servers) == 0 {
		return MCPNotePrefix + "none"
	}
	labels := make([]string, len(servers))
	for i, s := range servers {
		labels[i] = s.Label()
	}
	note := MCPNotePrefix + strings.Join(labels, ", ")
	if len(allow) > 0 {
		note += "; started with an allowlist of them, without --strict-mcp-config"
	}
	return note
}

// MCPNotePrefix starts the decision's reason that names its MCP servers.
const MCPNotePrefix = "MCP servers: "

// mcpFiles are the files of servers, in order, each once: one --mcp-config
// argument each.
func mcpFiles(servers []route.MCPServer) []string {
	var out []string
	for _, s := range servers {
		if s.Config != "" && !slices.Contains(out, s.Config) {
			out = append(out, s.Config)
		}
	}
	return out
}

// configRepo is the folder a repository's project_mcp is configured and read
// under for a worker in dir: the main checkout git names, also from a linked
// worktree, so planning, the launch guard and a restore read the same file.
// dir itself where git names no main checkout.
func configRepo(dir string) string {
	if main, ok := claudecode.MainWorktree(dir); ok && main != "" {
		return main
	}
	return dir
}

// RestoreMCP is the profile prof of a worker that qm up restores in its
// folder cwd, with the recorded MCP servers it keeps: an entry with exactly
// one of a file and a connector; a file while it is the project_mcp file of
// the worker's own repository or a catalogue file of cfg (a relative one, of
// an old record, resolved against that repository) and can be read; a
// connector while it is still a catalogue connector, its allowlist can be
// made again, and the guard passes for the Claude Code folder the worker
// recorded (qm's own for a record without one), to which it stays bound.
// The allowlist is made again from what is kept (nil without a connector).
// warning says what was dropped.
func RestoreMCP(cfg config.Config, prof route.Profile, cwd string) (route.Profile, string) {
	repo := cwd
	if top, _, err := reviewin.Repo(cwd); err == nil {
		repo = top
	}
	var files []string
	connectors := map[string]string{} // addressKey: the catalogue's spelling
	if f := cfg.ProjectMCPFile(configRepo(repo)); f != "" {
		files = append(files, f)
	}
	for _, e := range cfg.MCP {
		if e.Config != "" {
			files = append(files, filepath.Clean(e.Config))
		}
		if k, ok := addressKey(e.Connector); e.Connector != "" && ok {
			connectors[k] = e.Connector
		}
	}
	connector := func(address string) (string, bool) {
		k, ok := addressKey(address)
		if !ok {
			return "", false
		}
		c, ok := connectors[k]
		return c, ok
	}
	var kept []route.MCPServer
	var warn []string
	hasConnector := false
	for _, s := range prof.MCP {
		name := s.Name
		if name == "" {
			name = "project_mcp"
		}
		switch {
		case s.Config != "" && s.Connector != "":
			warn = append(warn, fmt.Sprintf("its recorded MCP server %s has both a file and a connector: started without it", name))
		case s.Config == "" && s.Connector == "":
			warn = append(warn, fmt.Sprintf("its recorded MCP server %s has neither a file nor a connector: started without it", name))
		case s.Connector != "":
			c, ok := connector(s.Connector)
			if !ok {
				warn = append(warn, fmt.Sprintf("its recorded connector %s is not a connector of the config's mcp catalogue: started without it", name))
				continue
			}
			s.Connector = c
			hasConnector = true
			kept = append(kept, s)
		default:
			f := s.Config
			if !filepath.IsAbs(f) {
				f = filepath.Join(repo, f)
			}
			s.Config = filepath.Clean(f)
			if !slices.Contains(files, s.Config) {
				warn = append(warn, fmt.Sprintf("its recorded MCP server %s is not a project_mcp or mcp catalogue file of the config: started without it", s.Label()))
				continue
			}
			rev, err := fileRev(s.Config)
			if err != nil {
				warn = append(warn, fmt.Sprintf("its recorded MCP server %s: %v: started without it", s.Label(), err))
				continue
			}
			// An unversioned digest is of an older spelling: the path rule
			// above took it, and it is stamped again below.
			if strings.HasPrefix(s.Rev, revVersion) && s.Rev != rev {
				warn = append(warn, fmt.Sprintf("its recorded MCP server %s: its file %s no longer defines the servers it was given: started without it", s.Label(), s.Config))
				continue
			}
			s.Rev = rev
			kept = append(kept, s)
		}
	}
	var allow []route.MCPAllow
	if hasConnector {
		dir, recorded := prof.Env[claudeConfigEnv]
		var err error
		if !recorded {
			dir, err = workerConfigDir()
		}
		if err == nil {
			allow, err = allowlist(kept)
		}
		if err == nil {
			err = checkGuard(dir, cwd, repo, kept)
		}
		if err == nil {
			prof.Env = maps.Clone(prof.Env)
			if prof.Env == nil {
				prof.Env = map[string]string{}
			}
			prof.Env[claudeConfigEnv] = dir
		} else {
			var names []string
			kept = slices.DeleteFunc(kept, func(s route.MCPServer) bool {
				if s.Connector != "" {
					names = append(names, s.Name)
				}
				return s.Connector != ""
			})
			allow = nil
			warn = append(warn, fmt.Sprintf("started without connector %s: %v", strings.Join(names, ", "), err))
		}
	}
	prof.MCP, prof.MCPAllow = kept, allow
	return prof, strings.Join(warn, "; ")
}
