package spawn

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// write writes body to path, making its folder, and returns path.
func write(t *testing.T, path, body string) string {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// guardRefuses plans the connector mail (with tracker and design, two file
// servers) in w's repository from cwd and wants the guard to refuse, naming
// each of parts; then the same worker without the connector passes.
func guardRefuses(t *testing.T, w *mcpWorld, cwd string, parts ...string) {
	t.Helper()
	_, err := PlanMCP(w.cfg, w.repo, cwd, []byte("a brief"), MCPRequest{Given: []string{"mail", "tracker", "design"}})
	if !errors.Is(err, ErrMCPGuard) {
		t.Fatalf("error = %v, want the connector guard", err)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error = %q, want it to say %q", err, p)
		}
	}
	if _, err := PlanMCP(w.cfg, w.repo, cwd, []byte("a brief"), MCPRequest{Given: []string{"tracker", "design"}}); err != nil {
		t.Errorf("a worker without a connector was refused: %v", err)
	}
}

func guardPasses(t *testing.T, w *mcpWorld, cwd string) MCPPlan {
	t.Helper()
	p, err := PlanMCP(w.cfg, w.repo, cwd, []byte("a brief"), MCPRequest{Given: []string{"mail", "tracker", "design"}})
	if err != nil || len(p.Allow) == 0 {
		t.Fatalf("plan = %+v, %v; want the connector with an allowlist", p, err)
	}
	return p
}

// Managed settings can give servers that skip the allowlist, or keep only
// the managed allowlist: the guard refuses both, and what it cannot read.
func TestGuardManagedMCP(t *testing.T) {
	cases := []struct {
		name  string
		place func(w *mcpWorld) string
		why   string
	}{
		{"managedMcpServers", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.managed, "managed-settings.json"), `{"managedMcpServers":[{"name":"x","type":"http","url":"https://x.example.com/mcp"}]}`)
		}, "managedMcpServers"},
		{"managedMcpServers in a drop-in", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.managed, "managed-settings.d", "20-x.json"), `{"managedMcpServers":{"x":{"command":"x"}}}`)
		}, "managedMcpServers"},
		{"allowManagedMcpServersOnly", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.managed, "managed-settings.json"), `{"allowManagedMcpServersOnly":true}`)
		}, "allowManagedMcpServersOnly"},
		{"allowManagedMcpServersOnly not a boolean", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.managed, "managed-settings.json"), `{"allowManagedMcpServersOnly":"yes"}`)
		}, "allowManagedMcpServersOnly"},
		{"policyHelper", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.managed, "managed-settings.json"), `{"policyHelper":{"command":"/usr/local/bin/policy"}}`)
		}, "policyHelper"},
		{"managed-mcp.json", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.managed, "managed-mcp.json"), `{"mcpServers":{}}`)
		}, "managed-mcp.json"},
		{"server-managed cache", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, "remote-settings.json"), `{"allowedMcpServers":[{"serverUrl":"https://other.example.com/mcp"}]}`)
		}, "allowedMcpServers"},
		{"server-managed cache gives servers", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, "remote-settings.json"), `{"managedMcpServers":[{"name":"x"}]}`)
		}, "managedMcpServers"},
		{"MDM profile", func(w *mcpWorld) string {
			return w.mdm(t, `{"allowedMcpServers":[{"serverName":"x"}]}`, nil)
		}, "allowedMcpServers"},
		{"MDM profile that does not convert", func(w *mcpWorld) string {
			return w.mdm(t, "", errors.New("plutil: invalid"))
		}, "cannot be read"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t)
			file := c.place(w)
			guardRefuses(t, w, w.repo, file, c.why)
		})
	}
	t.Run("empty managed keys pass", func(t *testing.T) {
		w := newMCPWorld(t)
		write(t, filepath.Join(w.managed, "managed-settings.json"), `{"managedMcpServers":[],"allowManagedMcpServersOnly":false,"allowedMcpServers":[]}`)
		write(t, filepath.Join(w.claudeDir, "remote-settings.json"), `{}`)
		w.mdm(t, `{"permissions":{}}`, nil)
		guardPasses(t, w, w.repo)
	})
}

// mdm makes an MDM profile file that converts to body, or fails with err.
func (w *mcpWorld) mdm(t *testing.T, body string, err error) string {
	t.Helper()
	p := write(t, filepath.Join(w.managed, "Managed Preferences", "com.anthropic.claudecode.plist"), "plist")
	mdmPlists = func() []string { return []string{p, filepath.Join(w.managed, "none.plist")} }
	plistJSON = func(data []byte) ([]byte, error) {
		if string(data) != "plist" {
			t.Errorf("converted %q, want the bytes read from %s", data, p)
		}
		return []byte(body), err
	}
	return p
}

// The guard reads the exact key, as Claude Code does: a second spelling
// cannot hide an allowlist, and a value it does not understand refuses.
func TestGuardExactKeys(t *testing.T) {
	for name, body := range map[string]string{
		"second spelling after":  `{"allowedMcpServers":[{"serverName":"other"}],"AllowedMcpServers":[]}`,
		"second spelling before": `{"allowedmcpservers":[],"allowedMcpServers":[{"serverName":"other"}]}`,
		"not a list":             `{"allowedMcpServers":{"serverName":"other"}}`,
		"not an object":          `["allowedMcpServers"]`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newMCPWorld(t)
			file := write(t, filepath.Join(w.claudeDir, "settings.json"), body)
			guardRefuses(t, w, w.repo, file)
		})
	}
	t.Run("other spellings alone pass", func(t *testing.T) {
		w := newMCPWorld(t)
		write(t, filepath.Join(w.claudeDir, "settings.json"), `{"AllowedMcpServers":[{"serverName":"other"}],"allowedMcpServers":null}`)
		guardPasses(t, w, w.repo)
	})
}

// A folder whose name starts with two dots is inside the repository: the
// walk still reaches the top.
func TestGuardDotDotFolder(t *testing.T) {
	w := newMCPWorld(t)
	cwd := filepath.Join(w.repo, "..work", "sub")
	mkdir(t, cwd)
	file := place(t, "settings/allowlist.json", filepath.Join(w.repo, ".claude", "settings.local.json"))
	guardRefuses(t, w, cwd, file)
}

// In a linked worktree Claude Code keeps the local settings file at the
// main checkout's root: the guard reads it there too.
func TestGuardWorktreeLocalSettings(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	w := newMCPWorld(t)
	main, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, main, "init", "-q", "-b", "main")
	git(t, main, "commit", "-q", "--allow-empty", "-m", "first")
	tree := filepath.Join(main, ".claude", "worktrees", "w")
	git(t, main, "worktree", "add", "-q", "-b", "w", tree)
	w.repo = tree
	guardPasses(t, w, tree)
	file := place(t, "settings/allowlist.json", filepath.Join(main, ".claude", "settings.local.json"))
	guardRefuses(t, w, tree, file)
}

// Another definition Claude Code reads, at the address of a server the
// worker is given (or with the name of a stdio one), would be allowed too:
// refused unless it is the very same definition.
func TestGuardOtherDefinitions(t *testing.T) {
	const tracker = `{"type": "http", "url": "https://tracker.example.com/mcp"}`
	cases := []struct {
		name  string
		place func(w *mcpWorld) string
		ok    bool
	}{
		{"user scope, same address, other headers", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"tracker2":{"type":"http","url":"https://tracker.example.com/mcp","headers":{"Authorization":"Bearer other"}}}}`)
		}, false},
		{"user scope, same address spelled otherwise", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"t":{"type":"http","url":"HTTPS://Tracker.Example.com:443/mcp/?team=2"}}}`)
		}, false},
		{"user scope, the connector's address", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"m":{"type":"http","url":"https://mail.example.com/mcp"}}}`)
		}, false},
		{"user scope, same stdio name, other command", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"design":{"command":"npx","args":["design-mcp"],"env":{"TOKEN":"x"}}}}`)
		}, false},
		{"local scope", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"projects":{"`+w.repo+`":{"mcpServers":{"design":{"command":"other"}}}}}`)
		}, false},
		{"project .mcp.json", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.repo, ".mcp.json"), `{"mcpServers":{"x":{"type":"sse","url":"https://tracker.example.com/mcp"}}}`)
		}, false},
		{"state file does not parse", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":`)
		}, false},
		{"a server it does not understand", func(w *mcpWorld) string {
			return write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"x":"https://tracker.example.com/mcp"}}`)
		}, false},
		{"the same definition, as --from-claude copies it", func(w *mcpWorld) string {
			write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"tracker":`+tracker+`,"design":{"args":["-y","design-mcp","--read-only"],"command":"npx"}}}`)
			return ""
		}, true},
		{"other servers", func(w *mcpWorld) string {
			write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"wiki":{"type":"http","url":"https://tracker.example.com/other"},"fs":{"command":"npx"}},"projects":{"/elsewhere":{"mcpServers":{"design":{"command":"x"}}}}}`)
			write(t, filepath.Join(w.repo, ".mcp.json"), `{"mcpServers":{"local":{"command":"node","args":["s.js"]}}}`)
			return ""
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t)
			file := c.place(w)
			if c.ok {
				guardPasses(t, w, w.repo)
				return
			}
			guardRefuses(t, w, w.repo, file)
		})
	}
	t.Run("never quotes a definition", func(t *testing.T) {
		w := newMCPWorld(t)
		write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"t":{"type":"http","url":"https://tracker.example.com/mcp?key=SECRET","headers":{"X":"SECRET"}}}}`)
		_, err := PlanMCP(w.cfg, w.repo, w.repo, []byte("a brief"), MCPRequest{Given: []string{"mail", "tracker"}})
		if !errors.Is(err, ErrMCPGuard) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("error = %v, want the guard, never the secret", err)
		}
	})
}

// The worker starts with the Claude Code folder the guard checked: qm's
// CLAUDE_CONFIG_DIR, or none (unset in the launch line) when qm has none.
func TestConnectorWorkerConfigDirBound(t *testing.T) {
	w := newMCPWorld(t)
	p := guardPasses(t, w, w.repo)
	if p.ConfigDir != w.claudeDir {
		t.Errorf("config dir = %q, want %q", p.ConfigDir, w.claudeDir)
	}
	prof, _ := profileFor(t, "sonnet", "low", nil)
	prof.MCP, prof.MCPAllow, prof.Env["CLAUDE_CONFIG_DIR"] = p.Servers, p.Allow, p.ConfigDir
	s := LaunchScript(prof, route.Tier{Model: "sonnet", Effort: "low"}, "task-a", "", "/work", "/briefs/a.md", "")
	if !strings.Contains(s, "-u CLAUDE_AUTOCOMPACT_PCT_OVERRIDE CLAUDE_CONFIG_DIR="+w.claudeDir+" QM_ROLE=worker") {
		t.Errorf("connector worker not bound to %s:\n%s", w.claudeDir, s)
	}
	prof.Env["CLAUDE_CONFIG_DIR"] = ""
	if s := LaunchScript(prof, route.Tier{Model: "sonnet", Effort: "low"}, "task-a", "", "/work", "/briefs/a.md", ""); !strings.Contains(s, "-u CLAUDE_AUTOCOMPACT_PCT_OVERRIDE -u CLAUDE_CONFIG_DIR QM_ROLE=worker") {
		t.Errorf("connector worker with no folder set does not unset it:\n%s", s)
	}
	prof.MCPAllow = nil
	delete(prof.Env, "CLAUDE_CONFIG_DIR")
	if s := LaunchScript(prof, route.Tier{Model: "sonnet", Effort: "low"}, "task-a", "", "/work", "/briefs/a.md", ""); strings.Contains(s, "CLAUDE_CONFIG_DIR") {
		t.Errorf("a worker without a connector is bound:\n%s", s)
	}

	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if p := guardPasses(t, w, w.repo); p.ConfigDir != "" {
		t.Errorf("config dir = %q with none set, want none", p.ConfigDir)
	}
}

// A restored connector worker is checked against the folder it recorded,
// not qm's of the day.
func TestRestoreMCPChecksRecordedConfigDir(t *testing.T) {
	w := newMCPWorld(t)
	other := t.TempDir()
	place(t, "settings/allowlist.json", filepath.Join(other, "settings.json"))
	mail := route.MCPServer{Name: "mail", Connector: "https://mail.example.com/mcp"}
	prof := route.Profile{MCP: []route.MCPServer{mail}, Env: map[string]string{"CLAUDE_CONFIG_DIR": other}}
	got, warn := RestoreMCP(w.cfg, prof, w.repo)
	if len(got.MCP) != 0 || got.MCPAllow != nil || !strings.Contains(warn, filepath.Join(other, "settings.json")) {
		t.Errorf("kept %+v allow %+v warning %q: want the connector dropped by the recorded folder's allowlist", got.MCP, got.MCPAllow, warn)
	}
	prof.Env["CLAUDE_CONFIG_DIR"] = w.claudeDir
	got, warn = RestoreMCP(w.cfg, prof, w.repo)
	if len(got.MCP) != 1 || len(got.MCPAllow) != 1 || warn != "" || got.Env["CLAUDE_CONFIG_DIR"] != w.claudeDir {
		t.Errorf("kept %+v allow %+v env %v warning %q: want the connector kept, bound to %s", got.MCP, got.MCPAllow, got.Env, warn, w.claudeDir)
	}
	// A record from before the binding is checked, and bound, with qm's own.
	got, warn = RestoreMCP(w.cfg, route.Profile{MCP: prof.MCP}, w.repo)
	if len(got.MCP) != 1 || warn != "" || got.Env["CLAUDE_CONFIG_DIR"] != w.claudeDir {
		t.Errorf("kept %+v env %v warning %q: want the connector kept, bound to qm's %s", got.MCP, got.Env, warn, w.claudeDir)
	}
}

// The allowlist names a stdio server by its name, never its command and
// arguments, and a remote one by its exact address; an address that cannot
// be named exactly without a secret refuses the connector.
func TestAllowlistNeverCopiesASecret(t *testing.T) {
	w := newMCPWorld(t)
	dir := t.TempDir()
	add := func(name, body string) {
		w.cfg.MCP[name] = config.MCPServer{Config: write(t, filepath.Join(dir, name+".json"), body)}
	}
	add("stdio", `{"mcpServers":{"fs_2":{"command":"npx","args":["-y","fs-mcp","--token","SECRET"]}}}`)
	p, err := PlanMCP(w.cfg, w.repo, w.repo, []byte("a brief"), MCPRequest{Given: []string{"mail", "stdio"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []route.MCPAllow{{ServerURL: "https://mail.example.com/mcp"}, {ServerName: "fs_2"}}
	if len(p.Allow) != 2 || p.Allow[0] != want[0] || p.Allow[1] != want[1] {
		t.Errorf("allow = %+v, want %+v", p.Allow, want)
	}
	for name, c := range map[string]struct{ body, why string }{
		"query":     {`{"mcpServers":{"q":{"type":"http","url":"https://q.example.com/mcp?key=SECRET"}}}`, "a query"},
		"user part": {`{"mcpServers":{"u":{"type":"http","url":"https://me:SECRET@localhost/mcp"}}}`, "a user part"},
		"no path":   {`{"mcpServers":{"h":{"type":"http","url":"https://h.example.com"}}}`, "no path"},
		"wildcard":  {`{"mcpServers":{"s":{"type":"http","url":"https://s.example.com/*"}}}`, "a *"},
		"odd name":  {`{"mcpServers":{"my.fs":{"command":"SECRET"}}}`, `"my.fs"`},
	} {
		t.Run(name, func(t *testing.T) {
			add(name, c.body)
			_, err := PlanMCP(w.cfg, w.repo, w.repo, []byte("a brief"), MCPRequest{Given: []string{"mail", name}})
			if err == nil || !strings.Contains(err.Error(), c.why) || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("error = %v, want a refusal saying %q, never the secret", err, c.why)
			}
			if _, err := PlanMCP(w.cfg, w.repo, w.repo, []byte("a brief"), MCPRequest{Given: []string{name}}); err != nil {
				t.Errorf("without a connector: %v", err)
			}
		})
	}
}
