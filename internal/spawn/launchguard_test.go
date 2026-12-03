package spawn

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// connectorLine is the launch words of a connector worker planned in w, and
// the claude command after qm mcp-launch's "--".
func connectorLine(t *testing.T, w *mcpWorld) (line, claude []string, servers []route.MCPServer) {
	t.Helper()
	p := guardPasses(t, w, w.repo)
	prof := route.Profile{MCP: p.Servers, MCPAllow: p.Allow, Env: map[string]string{claudeConfigEnv: p.ConfigDir}}
	line = claudeLine(prof, route.Tier{Model: "sonnet", Effort: "low"}, "w", briefFile{}, "")
	i := slices.Index(line, "mcp-launch")
	if i < 1 || line[i-1] != "qm" || line[i+1] != "--servers" || line[i+3] != "--" || line[i+4] != "claude" {
		t.Fatalf("a connector worker is not started through qm mcp-launch: %q", line)
	}
	if err := json.Unmarshal([]byte(line[i+2]), &servers); err != nil || !slices.Equal(servers, p.Servers) {
		t.Fatalf("--servers %q: %v, want %+v", line[i+2], err, p.Servers)
	}
	return line, line[i+4:], servers
}

// A connector worker's launch runs the guard again just before claude
// starts, with the environment claude starts with: what changed since the
// spawn (a settings file, the catalogue, the launch line, the home folder)
// refuses the launch. A worker with no MCP server starts claude directly.
func TestConnectorLaunchGuardedAtExec(t *testing.T) {
	plain := claudeLine(route.Profile{}, route.Tier{Model: "sonnet", Effort: "low"}, "w", briefFile{}, "")
	if slices.Contains(plain, "mcp-launch") {
		t.Errorf("a worker with no MCP server goes through the check: %q", plain)
	}

	refused := func(t *testing.T, err error, parts ...string) {
		t.Helper()
		if !errors.Is(err, ErrMCPGuard) {
			t.Fatalf("error = %v, want the connector guard", err)
		}
		for _, p := range parts {
			if !strings.Contains(err.Error(), p) {
				t.Errorf("error = %q, want it to say %q", err, p)
			}
		}
	}

	t.Run("unchanged", func(t *testing.T) {
		w := newMCPWorld(t)
		_, claude, servers := connectorLine(t, w)
		if err := GuardLaunch(w.cfg, servers, w.repo, claude); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("settings widened after the spawn", func(t *testing.T) {
		w := newMCPWorld(t)
		_, claude, servers := connectorLine(t, w)
		file := place(t, "settings/allowlist.json", filepath.Join(w.claudeDir, "settings.json"))
		refused(t, GuardLaunch(w.cfg, servers, w.repo, claude), file)
	})
	t.Run("connector gone from the catalogue", func(t *testing.T) {
		w := newMCPWorld(t)
		_, claude, servers := connectorLine(t, w)
		delete(w.cfg.MCP, "mail")
		refused(t, GuardLaunch(w.cfg, servers, w.repo, claude), "mail")
	})
	t.Run("server file now defines another server", func(t *testing.T) {
		w := newMCPWorld(t)
		file := filepath.Join(t.TempDir(), "tracker.json")
		writeMCP(t, file, `{"mcpServers": {"tracker": {"type": "http", "url": "https://tracker.example.com/mcp"}}}`)
		e := w.cfg.MCP["tracker"]
		e.Config = file
		w.cfg.MCP["tracker"] = e
		_, claude, servers := connectorLine(t, w)
		writeMCP(t, file, `{"mcpServers": {"tracker": {"type": "http", "url": "https://other.example.com/mcp"}}}`)
		refused(t, GuardLaunch(w.cfg, servers, w.repo, claude), "tracker", "no longer defines")
	})
	t.Run("launch line not the one the servers give", func(t *testing.T) {
		w := newMCPWorld(t)
		_, claude, servers := connectorLine(t, w)
		for name, change := range map[string]func([]string) []string{
			"strict flag added": func(a []string) []string { return append(a, "--strict-mcp-config") },
			"a file dropped": func(a []string) []string {
				i := slices.Index(a, "--mcp-config")
				return slices.Delete(slices.Clone(a), i, i+2)
			},
			"a wider allowlist": func(a []string) []string {
				a = slices.Clone(a)
				i := slices.Index(a, "--settings")
				a[i+1] = strings.Replace(a[i+1], `"allowedMcpServers":[`, `"allowedMcpServers":[{"serverUrl":"https://*"},`, 1)
				return a
			},
			"another program": func(a []string) []string { return append([]string{"sh", "-c"}, a[1:]...) },
		} {
			if err := GuardLaunch(w.cfg, servers, w.repo, change(claude)); !errors.Is(err, ErrMCPGuard) || !strings.Contains(err.Error(), "launch") {
				t.Errorf("%s: %v, want a refusal of the launch line", name, err)
			}
		}
	})
	t.Run("relative CLAUDE_CONFIG_DIR", func(t *testing.T) {
		w := newMCPWorld(t)
		_, claude, servers := connectorLine(t, w)
		t.Setenv(claudeConfigEnv, "claude")
		refused(t, GuardLaunch(w.cfg, servers, w.repo, claude), "not an absolute path")
	})
	t.Run("home folder of the launch, not of the spawn", func(t *testing.T) {
		w := newMCPWorld(t)
		t.Setenv(claudeConfigEnv, "")
		_ = os.Unsetenv(claudeConfigEnv)
		_, claude, servers := connectorLine(t, w)
		home := t.TempDir()
		t.Setenv("HOME", home)
		file := place(t, "settings/allowlist.json", filepath.Join(home, ".claude", "settings.json"))
		refused(t, GuardLaunch(w.cfg, servers, w.repo, claude), file)
	})
}

// A worker with file servers only goes through qm mcp-launch too: its files
// must still define what it was given when it starts. The launch line may
// hold only the options qm writes, and its settings only the keys qm
// writes, spelled exactly.
func TestLaunchGuardStrictWorkerAndOptions(t *testing.T) {
	w := newMCPWorld(t)
	file := filepath.Join(t.TempDir(), "tracker.json")
	writeMCP(t, file, `{"mcpServers": {"tracker": {"type": "http", "url": "https://tracker.example.com/mcp"}}}`)
	e := w.cfg.MCP["tracker"]
	e.Config = file
	w.cfg.MCP["tracker"] = e
	p, err := w.plan("a brief", []string{"tracker"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	prof := route.Profile{MCP: p.Servers, Permission: []string{"--permission-mode", "acceptEdits"}}
	line := claudeLine(prof, route.Tier{Model: "sonnet", Effort: "low"}, "w", briefFile{}, "")
	i := slices.Index(line, "mcp-launch")
	if i < 1 || line[i+3] != "--" {
		t.Fatalf("a worker with a file server is not started through qm mcp-launch: %q", line)
	}
	claude := append(slices.Clone(line[i+4:]), "--session-id", "s", "the first prompt")
	if err := GuardLaunch(w.cfg, p.Servers, w.repo, claude); err != nil {
		t.Fatalf("unchanged: %v", err)
	}
	settingsAt := slices.Index(claude, "--settings") + 1
	for name, change := range map[string]func([]string) []string{
		"strict flag dropped": func(a []string) []string {
			return slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == "--strict-mcp-config" })
		},
		"another working tree":        func(a []string) []string { return append(slices.Clone(a[:len(a)-1]), "--worktree", "x", a[len(a)-1]) },
		"an option qm does not write": func(a []string) []string { return append(slices.Clone(a[:len(a)-1]), "--add-dir", "/x", a[len(a)-1]) },
		"a joined option": func(a []string) []string {
			return append(slices.Clone(a[:len(a)-1]), "--mcp-config=/x.json", a[len(a)-1])
		},
		"two prompts": func(a []string) []string { return append(slices.Clone(a), "another") },
		"a settings key spelled otherwise": func(a []string) []string {
			a = slices.Clone(a)
			a[settingsAt] = strings.Replace(a[settingsAt], "{", `{"AllowedMcpServers":[{"serverUrl":"https://*"}],`, 1)
			return a
		},
		"a settings key qm does not write": func(a []string) []string {
			a = slices.Clone(a)
			a[settingsAt] = strings.Replace(a[settingsAt], "{", `{"enableAllProjectMcpServers":true,`, 1)
			return a
		},
	} {
		if err := GuardLaunch(w.cfg, p.Servers, w.repo, change(claude)); !errors.Is(err, ErrMCPGuard) || !strings.Contains(err.Error(), "launch") {
			t.Errorf("%s: %v, want a refusal of the launch line", name, err)
		}
	}
	writeMCP(t, file, `{"mcpServers": {"tracker": {"type": "http", "url": "https://other.example.com/mcp"}}}`)
	if err := GuardLaunch(w.cfg, p.Servers, w.repo, claude); !errors.Is(err, ErrMCPGuard) || !strings.Contains(err.Error(), "no longer defines") {
		t.Errorf("file replaced after the spawn: %v", err)
	}
}
