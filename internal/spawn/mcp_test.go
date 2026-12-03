package spawn

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// fixture is the absolute path of a file under testdata.
func fixture(t *testing.T, rel string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", rel))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// copyFixture copies testdata file rel to dst, making its folder.
func copyFixture(t *testing.T, rel, dst string) {
	t.Helper()
	b, err := os.ReadFile(fixture(t, rel))
	if err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Dir(dst))
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// mcpWorld is a config with a catalogue of three servers (two files and a
// connector), a repository with a project_mcp file, and an empty managed
// settings folder; Claude Code's folder is hermetic's.
type mcpWorld struct {
	cfg              config.Config
	repo, claudeDir  string
	managed, repoMCP string
}

func newMCPWorld(t *testing.T) *mcpWorld {
	t.Helper()
	w := &mcpWorld{claudeDir: hermetic(t), repo: t.TempDir(), managed: t.TempDir()}
	oldDir, oldPlists, oldPlist := managedSettingsDir, mdmPlists, plistJSON
	t.Cleanup(func() { managedSettingsDir, mdmPlists, plistJSON = oldDir, oldPlists, oldPlist })
	managedSettingsDir = func() string { return w.managed }
	mdmPlists = func() []string { return nil }
	plistJSON = func([]byte) ([]byte, error) { return nil, errors.New("no MDM profile in a test") }
	w.repoMCP = fixture(t, "mcp/repo.json")
	w.cfg = config.Defaults()
	w.cfg.MCP = map[string]config.MCPServer{
		"tracker": {Config: fixture(t, "mcp/tracker.json"), Match: []string{"tracker", "issue #"}},
		"design":  {Config: fixture(t, "mcp/design.json"), Match: []string{"mock-up", "design file"}},
		"mail":    {Connector: "https://mail.example.com/mcp", Match: []string{"mailbox"}},
	}
	return w
}

func (w *mcpWorld) withProjectMCP() *mcpWorld {
	w.cfg.ProjectMCP = map[string]string{w.repo: w.repoMCP}
	return w
}

func (w *mcpWorld) plan(brief string, given, without []string) (MCPPlan, error) {
	return PlanMCP(w.cfg, w.repo, w.repo, []byte(brief), MCPRequest{Given: given, Without: without})
}

func TestPlanMCPNames(t *testing.T) {
	cases := []struct {
		name    string
		project bool
		given   []string
		want    []string // labels
		note    string
	}{
		{"none", false, nil, nil, "MCP servers: none"},
		{"project_mcp only", true, nil, []string{"project_mcp"}, "MCP servers: project_mcp"},
		{"one", false, []string{"tracker"}, []string{"tracker"}, "MCP servers: tracker"},
		{"several in order", false, []string{"design", "tracker"}, []string{"design", "tracker"}, "MCP servers: design, tracker"},
		{"repeated once", false, []string{"tracker", "tracker"}, []string{"tracker"}, "MCP servers: tracker"},
		{"with project_mcp first", true, []string{"tracker"}, []string{"project_mcp", "tracker"}, "MCP servers: project_mcp, tracker"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t)
			if c.project {
				w.withProjectMCP()
			}
			p, err := w.plan("a brief", c.given, nil)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range p.Servers {
				got = append(got, s.Label())
			}
			if !reflect.DeepEqual(got, c.want) || p.Note() != c.note || p.Allow != nil {
				t.Errorf("servers %v note %q allow %v; want %v, %q, no allowlist", got, p.Note(), p.Allow, c.want, c.note)
			}
			if c.project && p.Servers[0].Config != w.repoMCP {
				t.Errorf("project server = %+v, want the project_mcp file", p.Servers[0])
			}
		})
	}
}

func TestPlanMCPRefusesUnknownName(t *testing.T) {
	w := newMCPWorld(t)
	for _, c := range []struct {
		name           string
		given, without []string
		want           string
	}{
		{"given", []string{"tracker", "nope"}, nil, `--mcp "nope" is not in the config's mcp catalogue (qm mcp list); it has design, mail, tracker`},
		{"waived", nil, []string{"nope"}, `--without-mcp "nope" is not in the config's mcp catalogue (qm mcp list); it has design, mail, tracker`},
		{"both", []string{"tracker"}, []string{"tracker"}, `tracker is both given (--mcp) and waived (--without-mcp)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := w.plan("a brief", c.given, c.without)
			if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want bad input saying %q", err, c.want)
			}
		})
	}
	w.cfg.MCP = map[string]config.MCPServer{}
	_, err := w.plan("a brief", []string{"tracker"}, nil)
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "the catalogue is empty: qm mcp add NAME adds one") {
		t.Errorf("empty catalogue: %v", err)
	}
}

func TestPlanMCPSpawnCheck(t *testing.T) {
	cases := []struct {
		name           string
		brief          string
		given, without []string
		project        bool
		twoEntries     bool
		want           []string // "" parts: no refusal
	}{
		{"no match", "Fix the parser.", nil, nil, false, false, nil},
		{"match refuses", "Close the issue #12 when done.", nil, nil, false, false,
			[]string{`The brief mentions "issue #", a pattern of MCP server tracker: add --mcp tracker, or --without-mcp tracker if this worker does not need it`}},
		{"case ignored", "Read the TRACKER ticket.", nil, nil, false, false, []string{`"tracker", a pattern of MCP server tracker`}},
		{"named passes", "Read the tracker ticket.", []string{"tracker"}, nil, false, false, nil},
		{"waived passes", "Read the tracker ticket.", nil, []string{"tracker"}, false, false, nil},
		{"two servers each named", "Read the tracker ticket and the mock-up.", nil, nil, false, false,
			[]string{"MCP server design", "MCP server tracker"}},
		{"pattern in two entries, one named", "See the shared board.", []string{"tracker"}, nil, false, true,
			[]string{`The brief mentions "Shared Board", a pattern of MCP server design`}},
		{"pattern in two entries, none named", "See the shared board.", nil, nil, false, true,
			[]string{"MCP server design", "MCP server tracker"}},
		{"connector matches too", "Look in the mailbox.", nil, nil, false, false, []string{"MCP server mail"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t)
			if c.twoEntries {
				for _, n := range []string{"tracker", "design"} {
					s := w.cfg.MCP[n]
					s.Match = append(s.Match, "Shared Board")
					w.cfg.MCP[n] = s
				}
			}
			for range 2 { // nothing is stored: the same call answers the same
				_, err := w.plan(c.brief, c.given, c.without)
				if c.want == nil {
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					continue
				}
				if !errors.Is(err, ErrMCPNeeded) || errors.Is(err, ErrInput) {
					t.Fatalf("error = %v, want ErrMCPNeeded", err)
				}
				for _, want := range c.want {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q, want it to say %q", err, want)
					}
				}
				if strings.Contains(c.name, ", one named") && strings.Contains(err.Error(), "server tracker") {
					t.Errorf("error = %q names tracker, which was given", err)
				}
			}
		})
	}
}

// A catalogue server whose file is the repository's project_mcp file is in
// the worker already: its patterns refuse nothing.
func TestPlanMCPProjectFileCountsAsGiven(t *testing.T) {
	w := newMCPWorld(t).withProjectMCP()
	w.cfg.MCP["wiki"] = config.MCPServer{Config: w.repoMCP, Match: []string{"wiki page"}}
	if _, err := w.plan("Update the wiki page.", nil, nil); err != nil {
		t.Errorf("refused a server the worker gets through project_mcp: %v", err)
	}
}

// The repository's project_mcp file is checked as a given file is: a
// worker is not reported to have a server it cannot load. A relative one is
// the repository's.
func TestPlanMCPProjectFile(t *testing.T) {
	w := newMCPWorld(t)
	w.cfg.ProjectMCP = map[string]string{w.repo: filepath.Join(w.repo, "gone.json")}
	_, err := w.plan("a brief", nil, nil)
	if err == nil || errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "the project_mcp file of "+w.repo+": its file "+filepath.Join(w.repo, "gone.json")+" cannot be read") {
		t.Errorf("error = %v, want the project file named", err)
	}
	copyFixture(t, "mcp/repo.json", filepath.Join(w.repo, "servers.json"))
	w.cfg.ProjectMCP[w.repo] = "servers.json"
	p, err := w.plan("a brief", nil, nil)
	if err != nil || len(p.Servers) != 1 || p.Servers[0].Config != filepath.Join(w.repo, "servers.json") {
		t.Errorf("relative project_mcp: %+v, %v; want it resolved against the repository", p.Servers, err)
	}
	// Another spelling of the same file counts as given.
	w.cfg.MCP["wiki"] = config.MCPServer{Config: filepath.Join(w.repo, "sub", "..", "servers.json"), Match: []string{"wiki page"}}
	if _, err := w.plan("Update the wiki page.", nil, nil); err != nil {
		t.Errorf("refused a server the worker gets through project_mcp: %v", err)
	}
}

func TestPlanMCPFileSaidWhenAskedFor(t *testing.T) {
	w := newMCPWorld(t)
	w.cfg.MCP["gone"] = config.MCPServer{Config: filepath.Join(t.TempDir(), "gone.json")}
	w.cfg.MCP["empty"] = config.MCPServer{Config: fixture(t, "mcp/no-servers.json")}
	if _, err := w.plan("a brief", []string{"tracker"}, nil); err != nil {
		t.Fatalf("a bad file of a server not asked for stopped the spawn: %v", err)
	}
	for name, want := range map[string]string{"gone": "MCP server gone: its file " + w.cfg.MCP["gone"].Config + " cannot be read", "empty": "MCP server empty: its file " + w.cfg.MCP["empty"].Config + " defines no server"} {
		_, err := w.plan("a brief", []string{name}, nil)
		if err == nil || errors.Is(err, ErrInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want one saying %q", name, err, want)
		}
	}
}

func TestPlanMCPConnectorAllowlist(t *testing.T) {
	w := newMCPWorld(t).withProjectMCP()
	p, err := w.plan("a brief", []string{"mail", "design", "tracker"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []route.MCPAllow{
		{ServerURL: "https://wiki.example.com/sse"},
		{ServerURL: "https://mail.example.com/mcp"},
		{ServerName: "design"},
		{ServerURL: "https://tracker.example.com/mcp"},
	}
	if !reflect.DeepEqual(p.Allow, want) {
		t.Errorf("allow = %+v, want %+v", p.Allow, want)
	}
	note := "MCP servers: project_mcp, mail (connector), design, tracker; started with an allowlist of them, without --strict-mcp-config"
	if p.Note() != note {
		t.Errorf("note = %q, want %q", p.Note(), note)
	}

	// A definition Claude Code cannot load (http with no url) is refused by
	// its server's name, with or without a connector: the worker would not
	// have the server it is said to have.
	w.cfg.MCP["odd"] = config.MCPServer{Config: fixture(t, "mcp/no-address.json")}
	for _, given := range [][]string{{"mail", "odd"}, {"odd"}} {
		if _, err := w.plan("a brief", given, nil); err == nil || !strings.Contains(err.Error(), `MCP server odd: its file`) || !strings.Contains(err.Error(), `server "odd": a http server with no url`) {
			t.Errorf("%v: %v", given, err)
		}
	}
}

// The guard: a connector is refused while any settings file Claude Code
// reads sets an allowlist of its own (it would merge into the worker's), or
// cannot be read.
func TestPlanMCPConnectorGuard(t *testing.T) {
	cases := []struct {
		name  string
		place func(w *mcpWorld, cwd string) string // returns the file it wrote
		ok    bool
	}{
		{"none", func(w *mcpWorld, cwd string) string {
			copyFixture(t, "settings/plain.json", filepath.Join(w.claudeDir, "settings.json"))
			copyFixture(t, "settings/plain.json", filepath.Join(cwd, ".claude", "settings.json"))
			copyFixture(t, "settings/empty-allowlist.json", filepath.Join(cwd, ".claude", "settings.local.json"))
			copyFixture(t, "settings/plain.json", filepath.Join(w.managed, "managed-settings.json"))
			return ""
		}, true},
		{"user", func(w *mcpWorld, _ string) string {
			return place(t, "settings/allowlist.json", filepath.Join(w.claudeDir, "settings.json"))
		}, false},
		{"project", func(_ *mcpWorld, cwd string) string {
			return place(t, "settings/allowlist.json", filepath.Join(cwd, ".claude", "settings.json"))
		}, false},
		{"local", func(_ *mcpWorld, cwd string) string {
			return place(t, "settings/allowlist.json", filepath.Join(cwd, ".claude", "settings.local.json"))
		}, false},
		{"local at the repository root above the folder", func(w *mcpWorld, _ string) string {
			return place(t, "settings/allowlist.json", filepath.Join(w.repo, ".claude", "settings.local.json"))
		}, false},
		// Claude Code reads the shared file from the working folder only.
		{"shared at the repository root above the folder", func(w *mcpWorld, _ string) string {
			return place(t, "settings/allowlist.json", filepath.Join(w.repo, ".claude", "settings.json"))
		}, true},
		{"managed", func(w *mcpWorld, _ string) string {
			return place(t, "settings/allowlist.json", filepath.Join(w.managed, "managed-settings.json"))
		}, false},
		{"managed drop-in", func(w *mcpWorld, _ string) string {
			return place(t, "settings/allowlist.json", filepath.Join(w.managed, "managed-settings.d", "10-team.json"))
		}, false},
		{"broken file", func(_ *mcpWorld, cwd string) string {
			return place(t, "settings/broken.json", filepath.Join(cwd, ".claude", "settings.json"))
		}, false},
		{"unreadable file", func(w *mcpWorld, _ string) string {
			p := place(t, "settings/plain.json", filepath.Join(w.claudeDir, "settings.json"))
			if err := os.Chmod(p, 0o000); err != nil {
				t.Fatal(err)
			}
			return p
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t)
			cwd := filepath.Join(w.repo, "sub")
			mkdir(t, cwd)
			file := c.place(w, cwd)
			p, err := PlanMCP(w.cfg, w.repo, cwd, []byte("a brief"), MCPRequest{Given: []string{"mail"}})
			if c.ok {
				if err != nil || len(p.Allow) == 0 {
					t.Fatalf("plan = %+v, %v; want the connector with an allowlist", p, err)
				}
				return
			}
			if !errors.Is(err, ErrMCPGuard) || !strings.Contains(err.Error(), file) ||
				!strings.Contains(err.Error(), "spawn without --mcp mail") {
				t.Fatalf("error = %v, want the guard naming %s and the ways on", err, file)
			}
			// A worker with no connector starts with --strict-mcp-config: the
			// same settings do not concern it.
			if _, err := PlanMCP(w.cfg, w.repo, cwd, []byte("a brief"), MCPRequest{Given: []string{"tracker"}}); err != nil {
				t.Errorf("a worker without a connector was refused: %v", err)
			}
		})
	}
}

// The worker's folder may be given through a symlink while the repository's
// top comes from git, symlinks resolved: the guard still reaches the top's
// local settings.
func TestPlanMCPConnectorGuardThroughSymlink(t *testing.T) {
	w := newMCPWorld(t)
	top, err := filepath.EvalSymlinks(w.repo)
	if err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Join(top, "sub"))
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(top, "sub"), link); err != nil {
		t.Fatal(err)
	}
	file := place(t, "settings/allowlist.json", filepath.Join(top, ".claude", "settings.local.json"))
	_, err = PlanMCP(w.cfg, top, link, []byte("a brief"), MCPRequest{Given: []string{"mail"}})
	if !errors.Is(err, ErrMCPGuard) || !strings.Contains(err.Error(), file) {
		t.Fatalf("error = %v, want the guard naming %s", err, file)
	}
}

// place copies a fixture to dst and returns dst.
func place(t *testing.T, rel, dst string) string {
	t.Helper()
	copyFixture(t, rel, dst)
	return dst
}

func TestLaunchArgsMCP(t *testing.T) {
	hermetic(t)
	p, _ := profileFor(t, "sonnet", "low", nil)
	p.MCP = []route.MCPServer{{Config: "/cfg/repo.json"}, {Name: "tracker", Config: "/cfg/t.json"}, {Name: "same", Config: "/cfg/repo.json"}}
	s := LaunchScript(p, route.Tier{Model: "sonnet", Effort: "low"}, "task-a", "", "/work", "/briefs/a.md", "")
	if !strings.Contains(s, "--strict-mcp-config --mcp-config /cfg/repo.json --mcp-config /cfg/t.json --settings ") ||
		strings.Count(s, "--mcp-config") != 2 || strings.Contains(s, "allowedMcpServers") {
		t.Errorf("file servers: want strict, one --mcp-config per file, no allowlist:\n%s", s)
	}

	p.MCP = []route.MCPServer{{Name: "mail", Connector: "https://mail.example.com/mcp"}, {Name: "tracker", Config: "/cfg/t.json"}, {Name: "design", Config: "/cfg/d.json"}}
	p.MCPAllow = []route.MCPAllow{{ServerURL: "https://mail.example.com/mcp"}, {ServerURL: "https://tracker.example.com/mcp"}, {ServerName: "design"}}
	s = LaunchScript(p, route.Tier{Model: "sonnet", Effort: "low"}, "task-a", "", "/work", "/briefs/a.md", "")
	if strings.Contains(s, "--strict-mcp-config") || !strings.Contains(s, " --mcp-config /cfg/t.json --mcp-config /cfg/d.json --settings ") ||
		!strings.Contains(s, `"allowedMcpServers":[{"serverUrl":"https://mail.example.com/mcp"},{"serverUrl":"https://tracker.example.com/mcp"},{"serverName":"design"}]`) {
		t.Errorf("connector: want no strict flag, the file, the allowlist in the settings:\n%s", s)
	}
}

func TestRestoreMCP(t *testing.T) {
	tracker := route.MCPServer{Name: "tracker", Config: ""}
	mail := route.MCPServer{Name: "mail", Connector: "https://mail.example.com/mcp"}
	cases := []struct {
		name      string
		recorded  func(w *mcpWorld) []route.MCPServer
		change    func(w *mcpWorld)
		want      func(w *mcpWorld) []route.MCPServer
		allow     bool
		warnParts []string
	}{
		{"old record, file still project_mcp", func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{{Config: w.repoMCP}} },
			nil, func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{{Config: w.repoMCP}} }, false, nil},
		{"file no longer in the config", func(w *mcpWorld) []route.MCPServer {
			return []route.MCPServer{{Config: w.repoMCP}, w.tracker(tracker)}
		}, func(w *mcpWorld) { delete(w.cfg.MCP, "tracker") },
			func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{{Config: w.repoMCP}} }, false,
			[]string{"its recorded MCP server tracker", "is not a project_mcp or mcp catalogue file of the config: started without it"}},
		{"file unreadable", func(w *mcpWorld) []route.MCPServer {
			return []route.MCPServer{{Name: "gone", Config: w.cfg.MCP["gone"].Config}}
		}, nil, func(*mcpWorld) []route.MCPServer { return nil }, false, []string{"its recorded MCP server gone", "cannot be read", ": started without it"}},
		{"connector kept, allowlist again", func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{mail, w.tracker(tracker)} },
			nil, func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{mail, w.tracker(tracker)} }, true, nil},
		{"connector gone from the catalogue", func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{mail, w.tracker(tracker)} },
			func(w *mcpWorld) { delete(w.cfg.MCP, "mail") },
			func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{w.tracker(tracker)} }, false,
			[]string{"its recorded connector mail is not a connector of the config's mcp catalogue: started without it"}},
		{"guard fails", func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{mail, w.tracker(tracker)} },
			func(w *mcpWorld) {
				copyFixture(t, "settings/allowlist.json", filepath.Join(w.claudeDir, "settings.json"))
			},
			func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{w.tracker(tracker)} }, false,
			[]string{"started without connector mail:", "settings.json"}},
		{"entry with both a file and a connector", func(w *mcpWorld) []route.MCPServer {
			return []route.MCPServer{{Name: "mail", Connector: mail.Connector, Config: "/retired/servers.json"}, w.tracker(tracker)}
		}, nil, func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{w.tracker(tracker)} }, false,
			[]string{"its recorded MCP server mail has both a file and a connector: started without it"}},
		{"entry with neither", func(w *mcpWorld) []route.MCPServer { return []route.MCPServer{{Name: "odd"}} },
			nil, func(*mcpWorld) []route.MCPServer { return nil }, false,
			[]string{"its recorded MCP server odd has neither a file nor a connector: started without it"}},
		{"another repository's project_mcp file", func(w *mcpWorld) []route.MCPServer {
			return []route.MCPServer{{Name: "tracker", Config: w.cfg.MCP["tracker"].Config}}
		}, func(w *mcpWorld) {
			w.cfg.ProjectMCP["/other/repo"] = w.cfg.MCP["tracker"].Config
			delete(w.cfg.MCP, "tracker")
		}, func(*mcpWorld) []route.MCPServer { return nil }, false,
			[]string{"its recorded MCP server tracker", "is not a project_mcp or mcp catalogue file of the config"}},
		{"old record, relative file of the repository", func(w *mcpWorld) []route.MCPServer {
			return []route.MCPServer{{Config: "servers.json"}}
		}, func(w *mcpWorld) {
			copyFixture(t, "mcp/repo.json", filepath.Join(w.repo, "servers.json"))
			w.cfg.ProjectMCP[w.repo] = "servers.json"
		}, func(w *mcpWorld) []route.MCPServer {
			return []route.MCPServer{{Config: filepath.Join(w.repo, "servers.json")}}
		}, false, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t).withProjectMCP()
			w.cfg.MCP["gone"] = config.MCPServer{Config: filepath.Join(t.TempDir(), "gone.json")}
			rec := c.recorded(w)
			if c.change != nil {
				c.change(w)
			}
			got, warn := RestoreMCP(w.cfg, route.Profile{MCP: rec}, w.repo)
			kept, allow := got.MCP, got.MCPAllow
			// A kept file, recorded with no identity (an old record), is
			// bound from now on to what it defines today.
			for i, s := range kept {
				if (s.Config != "") != (s.Rev != "") {
					t.Errorf("kept %+v: a file needs an identity, a connector none", s)
				}
				kept[i].Rev = ""
			}
			if want := c.want(w); !reflect.DeepEqual(kept, want) {
				t.Errorf("kept %+v, want %+v", kept, want)
			}
			if (len(allow) > 0) != c.allow {
				t.Errorf("allow = %+v, want an allowlist: %v", allow, c.allow)
			}
			if c.warnParts == nil && warn != "" {
				t.Errorf("warning %q, want none", warn)
			}
			for _, part := range c.warnParts {
				if !strings.Contains(warn, part) {
					t.Errorf("warning %q lacks %q", warn, part)
				}
			}
		})
	}
}

// A restored worker keeps a file server only while its file still defines
// what it was given (the identity recorded at the spawn), not merely while
// the path is the same; a connector while the catalogue names the same
// endpoint, however spelled.
func TestRestoreMCPKeepsOnlyTheSameEntry(t *testing.T) {
	const tracker = `{"mcpServers": {"tracker": {"type": "http", "url": "https://tracker.example.com/mcp"}}}`
	for _, c := range []struct {
		name      string
		change    func(w *mcpWorld, file string)
		kept      []string
		warnParts []string
	}{
		{"unchanged", nil, []string{"", "tracker", "mail"}, nil},
		{"same servers, spacing, key order and a header changed", func(w *mcpWorld, file string) {
			writeMCP(t, file, `{"mcpServers":{"tracker":{"headers":{"Authorization":"Bearer new"},"url":"HTTPS://Tracker.Example.com:443/mcp","type":"streamable-http"}}}`)
		}, []string{"", "tracker", "mail"}, nil},
		{"recreated at the same path with another endpoint", func(w *mcpWorld, file string) {
			writeMCP(t, file, `{"mcpServers": {"tracker": {"type": "http", "url": "https://other.example.com/mcp"}}}`)
		}, []string{"", "mail"}, []string{"its recorded MCP server tracker", "no longer defines the servers it was given: started without it"}},
		{"a server added to the file", func(w *mcpWorld, file string) {
			writeMCP(t, file, `{"mcpServers": {"tracker": {"type": "http", "url": "https://tracker.example.com/mcp"}, "extra": {"command": "npx"}}}`)
		}, []string{"", "mail"}, []string{"its recorded MCP server tracker", "no longer defines the servers it was given"}},
		{"the project_mcp file changed", func(w *mcpWorld, _ string) {
			writeMCP(t, w.repoMCP, `{"mcpServers": {"wiki": {"type": "sse", "url": "https://wiki.example.com/other"}}}`)
		}, []string{"tracker", "mail"}, []string{"its recorded MCP server project_mcp", "no longer defines the servers it was given"}},
		{"connector spelled another way", func(w *mcpWorld, _ string) {
			w.cfg.MCP["mail"] = config.MCPServer{Connector: "HTTPS://Mail.Example.com:443/mcp"}
		}, []string{"", "tracker", "mail"}, nil},
		{"connector at another endpoint", func(w *mcpWorld, _ string) {
			w.cfg.MCP["mail"] = config.MCPServer{Connector: "https://mail.example.com/other"}
		}, []string{"", "tracker"}, []string{"its recorded connector mail is not a connector of the config's mcp catalogue"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t)
			dir := t.TempDir()
			file := filepath.Join(dir, "tracker.json")
			writeMCP(t, file, tracker)
			w.repoMCP = filepath.Join(dir, "repo.json")
			copyFixture(t, "mcp/repo.json", w.repoMCP)
			w.withProjectMCP()
			w.cfg.MCP["tracker"] = config.MCPServer{Config: file}
			p, err := w.plan("a brief", []string{"tracker", "mail"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range p.Servers {
				if s.Connector == "" && s.Rev == "" {
					t.Fatalf("file server %s planned without its identity", s.Label())
				}
			}
			if c.change != nil {
				c.change(w, file)
			}
			got, warn := RestoreMCP(w.cfg, route.Profile{MCP: p.Servers}, w.repo)
			var kept []string
			for _, s := range got.MCP {
				kept = append(kept, s.Name)
			}
			if !reflect.DeepEqual(kept, c.kept) {
				t.Errorf("kept %q, want %q (warning %q)", kept, c.kept, warn)
			}
			if c.warnParts == nil && warn != "" {
				t.Errorf("warning %q, want none", warn)
			}
			for _, part := range c.warnParts {
				if !strings.Contains(warn, part) {
					t.Errorf("warning %q lacks %q", warn, part)
				}
			}
			if strings.Contains(warn, "Bearer") || strings.Contains(warn, "other.example.com") {
				t.Errorf("warning %q quotes the file", warn)
			}
		})
	}
}

// writeMCP writes body to the MCP config file path.
func writeMCP(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tracker is s with the catalogue's tracker file.
func (w *mcpWorld) tracker(s route.MCPServer) route.MCPServer {
	s.Config = w.cfg.MCP["tracker"].Config
	return s
}
