package spawn

import (
	"bytes"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Claude Code reads the shared .claude/settings.json from the session's
// working folder only, and the local settings.local.json from the
// repository's root (the main checkout's in a linked worktree), and still
// from the working folder where an older version left one. The guard reads
// each scope where Claude Code does: a shared file elsewhere is not the
// worker's, and refusing it would refuse the connector every time.
func TestGuardSettingsScopes(t *testing.T) {
	cases := []struct {
		name string
		file func(w *mcpWorld, sub string) string
		ok   bool
	}{
		{"shared at the repository's root, worker in a sub-folder", func(w *mcpWorld, _ string) string {
			return filepath.Join(w.repo, ".claude", "settings.json")
		}, true},
		{"shared at the worker's folder", func(_ *mcpWorld, sub string) string {
			return filepath.Join(sub, ".claude", "settings.json")
		}, false},
		{"shared between the two", func(w *mcpWorld, _ string) string {
			return filepath.Join(w.repo, "a", ".claude", "settings.json")
		}, true},
		{"local at the repository's root", func(w *mcpWorld, _ string) string {
			return filepath.Join(w.repo, ".claude", "settings.local.json")
		}, false},
		{"local left at the worker's folder", func(_ *mcpWorld, sub string) string {
			return filepath.Join(sub, ".claude", "settings.local.json")
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t)
			sub := filepath.Join(w.repo, "a", "b")
			mkdir(t, sub)
			file := place(t, "settings/allowlist.json", c.file(w, sub))
			if c.ok {
				guardPasses(t, w, sub)
				return
			}
			guardRefuses(t, w, sub, file)
		})
	}
}

// A worker in a linked worktree does not read the main checkout's shared
// settings: an allowlist there is not refused (its local one is, see
// TestGuardWorktreeLocalSettings).
func TestGuardWorktreeIgnoresMainSharedSettings(t *testing.T) {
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
	place(t, "settings/allowlist.json", filepath.Join(main, ".claude", "settings.json"))
	guardPasses(t, w, tree)
}

// Another definition is compared the way Claude Code reads it: its address
// with dot segments removed and escapes of plain characters decoded; an
// address with a variable, which Claude Code expands and qm cannot, is
// refused; and a copy of one of the worker's servers counts as the same
// server only under the same name.
func TestGuardComparesLikeClaudeCode(t *testing.T) {
	for name, body := range map[string]string{
		"dot segments":               `{"mcpServers":{"t":{"type":"http","url":"https://tracker.example.com/x/../mcp"}}}`,
		"an escaped plain letter":    `{"mcpServers":{"t":{"type":"http","url":"https://tracker.example.com/%6dcp"}}}`,
		"a variable":                 `{"mcpServers":{"t":{"type":"http","url":"https://${TRACKER_HOST}/mcp"}}}`,
		"a variable in the path":     `{"mcpServers":{"t":{"type":"http","url":"https://tracker.example.com/${P}"}}}`,
		"a copy under a second name": `{"mcpServers":{"tracker-copy":{"type": "http", "url": "https://tracker.example.com/mcp"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newMCPWorld(t)
			file := write(t, filepath.Join(w.claudeDir, ".claude.json"), body)
			guardRefuses(t, w, w.repo, file)
		})
	}
	// A variable after a host none of the worker's servers has cannot make
	// it one of them.
	w := newMCPWorld(t)
	write(t, filepath.Join(w.claudeDir, ".claude.json"), `{"mcpServers":{"t":{"type":"http","url":"https://elsewhere.example.com/${P}"}}}`)
	guardPasses(t, w, w.repo)
}

// On WSL Claude Code can take managed settings and policy from Windows,
// which qm does not read: a connector is refused there.
func TestGuardRefusesOnWSL(t *testing.T) {
	old := onWSL
	t.Cleanup(func() { onWSL = old })
	onWSL = func() bool { return true }
	w := newMCPWorld(t)
	guardRefuses(t, w, w.repo, "WSL")
}

// A FIFO (or any file that is not regular) where the guard reads settings,
// state or servers is refused at once, never waited on.
func TestGuardSpecialFiles(t *testing.T) {
	for name, path := range map[string]func(w *mcpWorld) string{
		"user settings": func(w *mcpWorld) string { return filepath.Join(w.claudeDir, "settings.json") },
		"state file":    func(w *mcpWorld) string { return filepath.Join(w.claudeDir, ".claude.json") },
		".mcp.json":     func(w *mcpWorld) string { return filepath.Join(w.repo, ".mcp.json") },
		"managed file":  func(w *mcpWorld) string { return filepath.Join(w.managed, "managed-settings.json") },
		"MDM profile": func(w *mcpWorld) string {
			p := filepath.Join(w.managed, "profile.plist")
			mdmPlists = func() []string { return []string{p} }
			return p
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newMCPWorld(t)
			p := path(w)
			mkdir(t, filepath.Dir(p))
			if err := syscall.Mkfifo(p, 0o600); err != nil {
				t.Skip("no FIFO here:", err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := PlanMCP(w.cfg, w.repo, w.repo, []byte("a brief"), MCPRequest{Given: []string{"mail", "tracker"}})
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, ErrMCPGuard) || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "not a regular file") {
					t.Errorf("error = %v, want the guard naming %s as not a regular file", err, p)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the guard blocked on a FIFO")
			}
		})
	}
}

// The MDM profile is converted from the bytes the guard read (a regular
// file, bounded), never by opening its path again.
func TestPlistConvertsTheBytesRead(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("plutil is macOS's")
	}
	w := newMCPWorld(t)
	_ = w // newMCPWorld stubs the converter; take the real one back.
	plistJSON = defaultPlistJSON
	b, err := plistJSON([]byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>allowedMcpServers</key><array/></dict></plist>`))
	if err != nil || string(bytes.TrimSpace(b)) != `{"allowedMcpServers":[]}` {
		t.Errorf("converted %q, %v", b, err)
	}
}
