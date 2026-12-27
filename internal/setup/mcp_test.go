package setup

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
)

// secrets are the fixture values that stand for a header or an
// environment value: qm mcp never prints them.
var secrets = []string{"fixture-header-value", "fixture-env-value", "X-Fixture-Header", "DESIGN_FIXTURE_ENV"}

// mcpIsolate points the config and Claude Code's folder at temporary ones,
// with the testdata claude.json as the user's Claude Code config. It returns
// the config file's path.
func mcpIsolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	claude := filepath.Join(home, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	if err := os.MkdirAll(claude, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(mcpFixture(t, "claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claude, ".claude.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func mcpFixture(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", "mcp", name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func qmDir(t *testing.T) string {
	t.Helper()
	p, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(filepath.Dir(p), "mcp")
}

// writeCfg writes a config file with a key qm mcp does not know, which it
// must keep.
func writeCfg(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readCfgMap(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func entry(t *testing.T, path, name string) map[string]any {
	t.Helper()
	cat, _ := readCfgMap(t, path)["mcp"].(map[string]any)
	e, _ := cat[name].(map[string]any)
	return e
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func noSecrets(t *testing.T, out string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("output shows %q:\n%s", s, out)
		}
	}
}

func TestMCPAddURLWritesFileAndKeepsTheRest(t *testing.T) {
	cfg := mcpIsolate(t)
	const before = `{"read_budget": 5, "unknown_key": 1}` + "\n"
	writeCfg(t, cfg, before)
	var out bytes.Buffer
	err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp", Match: []string{"tracker", "issue #"}}, &out)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(qmDir(t), "tracker.json")
	want := map[string]any{"config": file, "match": []any{"tracker", "issue #"}}
	if got := entry(t, cfg, "tracker"); !reflect.DeepEqual(got, want) {
		t.Errorf("entry = %v, want %v", got, want)
	}
	m := readCfgMap(t, cfg)
	if m["read_budget"] != 5.0 || m["unknown_key"] != 1.0 {
		t.Errorf("config lost its other keys: %v", m)
	}
	var f map[string]map[string]map[string]any
	b, _ := os.ReadFile(file)
	if err := json.Unmarshal(b, &f); err != nil || f["mcpServers"]["tracker"]["url"] != "https://tracker.example.com/mcp" || f["mcpServers"]["tracker"]["type"] != "http" {
		t.Errorf("server file = %s, %v", b, err)
	}
	if mode(t, file) != 0o600 || mode(t, qmDir(t)) != 0o700 || mode(t, cfg) != 0o600 {
		t.Errorf("modes: file %v folder %v config %v", mode(t, file), mode(t, qmDir(t)), mode(t, cfg))
	}
	backups, _ := filepath.Glob(cfg + ".qm-backup-*")
	if len(backups) != 1 {
		t.Fatalf("backups = %v, want one", backups)
	}
	if b, _ := os.ReadFile(backups[0]); string(b) != before || mode(t, backups[0]) != 0o600 {
		t.Errorf("backup = %q mode %v, want the config as it was, 0600", b, mode(t, backups[0]))
	}
	if !strings.Contains(out.String(), "Backup: "+backups[0]) || !strings.Contains(out.String(), "tracker") {
		t.Errorf("output:\n%s", out.String())
	}
	if c, err := config.Load(); err != nil || c.MCP["tracker"].Config != file {
		t.Errorf("config does not load the entry: %+v, %v", c.MCP, err)
	}
}

// Claude Code finds a stored login by the server's name: an address the
// user's own config has under another name is pointed out.
func TestMCPAddURLPointsToTheLoginsName(t *testing.T) {
	mcpIsolate(t)
	var out bytes.Buffer
	if err := MCPAdd(MCPAddRequest{Name: "tk", URL: "https://tracker.example.com/mcp"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "your Claude Code config has https://tracker.example.com/mcp as server tracker") ||
		!strings.Contains(out.String(), "qm mcp add tk --from-claude tracker") {
		t.Errorf("output:\n%s", out.String())
	}
	out.Reset()
	if err := MCPAdd(MCPAddRequest{Name: "other", URL: "https://other.example.com/mcp"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "--from-claude") {
		t.Errorf("a note for an address the config does not have:\n%s", out.String())
	}
}

// With no config yet there is nothing to back up: the file is created.
func TestMCPAddNoConfigYet(t *testing.T) {
	cfg := mcpIsolate(t)
	if err := MCPAdd(MCPAddRequest{Name: "mail", Connector: "https://mail.example.com/mcp", Match: []string{"mailbox"}}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := entry(t, cfg, "mail"); !reflect.DeepEqual(got, map[string]any{"connector": "https://mail.example.com/mcp", "match": []any{"mailbox"}}) {
		t.Errorf("entry = %v", got)
	}
	if b, _ := filepath.Glob(cfg + ".qm-backup-*"); len(b) != 0 {
		t.Errorf("backups = %v, want none", b)
	}
	if _, err := os.Stat(qmDir(t)); !os.IsNotExist(err) {
		t.Errorf("a connector wrote a server file: %v", err)
	}
}

func TestMCPAddFileKeepsItWhereItIs(t *testing.T) {
	cfg := mcpIsolate(t)
	src := mcpFixture(t, "with-header.json")
	wd, _ := os.Getwd()
	rel, err := filepath.Rel(wd, src)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := MCPAdd(MCPAddRequest{Name: "tracker", File: rel}, &out); err != nil {
		t.Fatal(err)
	}
	if got := entry(t, cfg, "tracker"); got["config"] != src || got["match"] != nil {
		t.Errorf("entry = %v, want the file's absolute path and no patterns", got)
	}
	if _, err := os.Stat(qmDir(t)); !os.IsNotExist(err) {
		t.Errorf("--file copied the file: %v", err)
	}
	noSecrets(t, out.String())
}

func TestMCPAddFromClaudeCopiesTheDefinition(t *testing.T) {
	cfg := mcpIsolate(t)
	var out bytes.Buffer
	if err := MCPAdd(MCPAddRequest{Name: "design-tool", FromClaude: "design", Match: []string{"mock-up"}}, &out); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(qmDir(t), "design-tool.json")
	if got := entry(t, cfg, "design-tool"); got["config"] != file {
		t.Errorf("entry = %v", got)
	}
	// The whole definition, environment included (the worker needs it),
	// under the server's own name, so a login stored for it is found.
	defs, err := config.ReadMCPFile(file)
	if err != nil || defs["design"].Command != "npx" {
		t.Fatalf("file servers = %+v, %v", defs, err)
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "fixture-env-value") {
		t.Errorf("the environment was not copied: %s", b)
	}
	if mode(t, file) != 0o600 {
		t.Errorf("mode %v", mode(t, file))
	}
	noSecrets(t, out.String())

	err = MCPAdd(MCPAddRequest{Name: "other", FromClaude: "nope"}, &out)
	if err == nil || !strings.Contains(err.Error(), `the server given to --from-claude is not an MCP server of your Claude Code config`) || !strings.Contains(err.Error(), "design, tracker") {
		t.Errorf("unknown server: %v", err)
	}
}

// A server of the user's Claude Code config that Claude Code could not load
// from a file is refused, never quoted, and nothing is written.
func TestMCPAddFromClaudeChecksTheDefinition(t *testing.T) {
	mcpIsolate(t)
	state := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")
	if err := os.WriteFile(state, []byte(`{"mcpServers":{"broken":{"type":"http","headers":{"X":"fixture-secret"}},"odd":"fixture-secret"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, []byte(`{"mcpServers":{"broken":{"type":"http","headers":{"X":"fixture-secret"}},"odd":"fixture-secret","workspace":{"command":"npx","env":{"X":"fixture-secret"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const given = "the server given to --from-claude, in your Claude Code config: "
	for server, want := range map[string]string{"broken": given + "a http server with no url", "odd": given + "not an object", "workspace": given + "a name Claude Code reserves"} {
		var out bytes.Buffer
		err := MCPAdd(MCPAddRequest{Name: "x-" + server, FromClaude: server}, &out)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error()+out.String(), "fixture-secret") {
			t.Errorf("%s: %v, want one saying %q and never quoting it", server, err, want)
		}
		if _, err := os.Stat(filepath.Join(qmDir(t), "x-"+server+".json")); !os.IsNotExist(err) {
			t.Errorf("%s: a file was written (%v)", server, err)
		}
	}
}

func TestMCPAddRefuses(t *testing.T) {
	cases := []struct {
		name string
		req  MCPAddRequest
		want string
	}{
		{"bad name", MCPAddRequest{Name: "My Tracker", URL: "https://a.example.com/mcp"}, "the name must be"},
		{"taken", MCPAddRequest{Name: "taken", URL: "https://a.example.com/mcp"}, "taken is in the catalogue already: qm mcp remove taken first"},
		{"no source", MCPAddRequest{Name: "x"}, "one of --url, --file, --from-claude or --connector"},
		{"two sources", MCPAddRequest{Name: "x", URL: "https://a.example.com/mcp", Connector: "https://a.example.com/mcp"}, "one of --url, --file, --from-claude or --connector"},
		{"short pattern", MCPAddRequest{Name: "x", URL: "https://a.example.com/mcp", Match: []string{"ab"}}, "has fewer than 3 characters"},
		{"url scheme", MCPAddRequest{Name: "x", URL: "ftp://a.example.com/mcp"}, "--url is not an http or https address"},
		{"url no host", MCPAddRequest{Name: "x", URL: "https:///mcp"}, `is not an http or https address`},
		{"connector any host", MCPAddRequest{Name: "x", Connector: "https://*/mcp"}, "address"},
		{"file with no server", MCPAddRequest{Name: "x", File: "testdata/mcp/no-servers.json"}, "defines no server"},
		{"file missing", MCPAddRequest{Name: "x", File: "testdata/mcp/none.json"}, "cannot be read"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := mcpIsolate(t)
			writeCfg(t, cfg, `{"mcp":{"taken":{"connector":"https://t.example.com/mcp"}}}`)
			err := MCPAdd(c.req, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want one saying %q", err, c.want)
			}
			if b, _ := filepath.Glob(cfg + ".qm-backup-*"); len(b) != 0 {
				t.Errorf("a refused add wrote a backup: %v", b)
			}
		})
	}
	// A file inside qm's own folder would be deleted by qm mcp remove.
	cfg := mcpIsolate(t)
	writeCfg(t, cfg, `{}`)
	own := filepath.Join(qmDir(t), "mine.json")
	writeCfg(t, own, `{"mcpServers":{"a":{"type":"http","url":"https://a.example.com/mcp"}}}`)
	if err := MCPAdd(MCPAddRequest{Name: "mine", File: own}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "the folder of the files qm writes") {
		t.Errorf("a file in qm's folder: %v", err)
	}
}

func TestMCPListHidesSecrets(t *testing.T) {
	cfg := mcpIsolate(t)
	missing := filepath.Join(t.TempDir(), "gone.json")
	writeCfg(t, cfg, `{"mcp":{
		"tracker":{"config":"`+mcpFixture(t, "with-header.json")+`","match":["tracker","issue #"]},
		"gone":{"config":"`+missing+`"},
		"mail":{"connector":"https://mail.example.com/mcp","match":["mailbox"]}
	},"project_mcp":{"/work/repo":"`+mcpFixture(t, "with-header.json")+`"}}`)
	if err := MCPAdd(MCPAddRequest{Name: "design", FromClaude: "design"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := MCPList(&out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"tracker\n  file: " + mcpFixture(t, "with-header.json") + " (readable)\n  servers: tracker\n  match: \"tracker\", \"issue #\"\n",
		"design\n  file: " + filepath.Join(qmDir(t), "design.json") + " (readable, written by qm)\n  servers: design\n  match: none (given only with --mcp design)\n",
		"gone\n  file: " + missing + " (not readable: no such file or directory)\n",
		"mail\n  connector: https://mail.example.com/mcp (an account connector: the worker starts with an allowlist)\n  match: \"mailbox\"\n",
		"project_mcp (every worker of the repository):\n  /work/repo: " + mcpFixture(t, "with-header.json") + " (readable)\n    servers: tracker\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("list lacks %q:\n%s", want, s)
		}
	}
	noSecrets(t, s)
}

func TestMCPListEmpty(t *testing.T) {
	mcpIsolate(t)
	var out bytes.Buffer
	if err := MCPList(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "The mcp catalogue is empty: qm mcp add NAME") {
		t.Errorf("list:\n%s", out.String())
	}
}

func TestMCPRemove(t *testing.T) {
	cfg := mcpIsolate(t)
	if err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := MCPAdd(MCPAddRequest{Name: "mine", File: mcpFixture(t, "with-header.json")}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	written := filepath.Join(qmDir(t), "tracker.json")
	var out bytes.Buffer
	if err := MCPRemove("tracker", &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(written); !os.IsNotExist(err) || entry(t, cfg, "tracker") != nil {
		t.Errorf("tracker: file %v, entry %v; want both gone", err, entry(t, cfg, "tracker"))
	}
	if !strings.Contains(out.String(), "deleted its file "+written) {
		t.Errorf("output:\n%s", out.String())
	}
	out.Reset()
	if err := MCPRemove("mine", &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mcpFixture(t, "with-header.json")); err != nil || entry(t, cfg, "mine") != nil {
		t.Errorf("mine: the file qm did not write must stay (%v), the entry go (%v)", err, entry(t, cfg, "mine"))
	}
	if !strings.Contains(out.String(), "kept its file") {
		t.Errorf("output:\n%s", out.String())
	}
	if backups, _ := filepath.Glob(cfg + ".qm-backup-*"); len(backups) < 3 {
		t.Errorf("backups = %v, want one per change after the first", backups)
	}
	if err := MCPRemove("nope", &out); err == nil || !strings.Contains(err.Error(), `"nope" is not in the mcp catalogue`) {
		t.Errorf("unknown: %v", err)
	}
}

// qm reads project_mcp under the main checkout: a key of a linked worktree's
// folder is marked as not used.
func TestMCPListMarksAKeyOfALinkedWorktree(t *testing.T) {
	cfg := mcpIsolate(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, side := filepath.Join(base, "main"), filepath.Join(base, "side")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", main},
		{"-C", main, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "i"},
		{"-C", main, "worktree", "add", "-q", "-b", "side", side},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	file := mcpFixture(t, "with-header.json")
	writeCfg(t, cfg, `{"project_mcp":{"`+main+`":"`+file+`","`+side+`":"`+file+`"}}`)
	var out bytes.Buffer
	if err := MCPList(&out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	mark := "not used: qm reads the project_mcp of the main checkout, " + main
	// side sorts after main: what follows its line is its own.
	if _, under, found := strings.Cut(s, "  "+side+": "); !found || strings.Count(s, "not used") != 1 || !strings.Contains(under, mark) {
		t.Errorf("list:\n%s", s)
	}
}
