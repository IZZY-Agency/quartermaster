package spawn

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// A file server's identity takes an address as written where qm cannot
// read it (a ${VAR} template Claude Code expands), and keeps its path
// exactly: a file-only worker with a template spawns and restores, and a
// file whose address gained a final / is another server.
func TestFileRevTemplatesAndExactPaths(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "t.json")
	for _, c := range []struct {
		name, before, after string
		kept                bool
	}{
		{"template, unchanged", `{"mcpServers":{"t":{"type":"http","url":"https://${HOST}/mcp"}}}`, "", true},
		{"template, query changed", `{"mcpServers":{"t":{"type":"http","url":"https://${HOST}/mcp?k=a"}}}`, `{"mcpServers":{"t":{"type":"http","url":"https://${HOST}/mcp?k=b"}}}`, true},
		{"template, other host variable", `{"mcpServers":{"t":{"type":"http","url":"https://${HOST}/mcp"}}}`, `{"mcpServers":{"t":{"type":"http","url":"https://${OTHER}/mcp"}}}`, false},
		{"a final / added", `{"mcpServers":{"t":{"type":"http","url":"https://t.example.com/mcp"}}}`, `{"mcpServers":{"t":{"type":"http","url":"https://t.example.com/mcp/"}}}`, false},
		{"host case and default port", `{"mcpServers":{"t":{"type":"http","url":"https://t.example.com/mcp"}}}`, `{"mcpServers":{"t":{"type":"http","url":"HTTPS://T.Example.com:443/mcp"}}}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newMCPWorld(t)
			writeMCP(t, file, c.before)
			w.cfg.MCP["t"] = config.MCPServer{Config: file}
			p, err := w.plan("a brief", []string{"t"}, nil)
			if err != nil {
				t.Fatalf("a file-only worker with this file: %v", err)
			}
			if c.after != "" {
				writeMCP(t, file, c.after)
			}
			got, warn := RestoreMCP(w.cfg, route.Profile{MCP: p.Servers}, w.repo)
			if kept := len(got.MCP) == 1; kept != c.kept {
				t.Errorf("kept %v, want %v (warning %q)", kept, c.kept, warn)
			}
		})
	}
}

// The launch guard takes no file without its identity: the path-only rule
// is for old records that qm up restores, which it stamps.
func TestGuardLaunchNeedsEveryFilesIdentity(t *testing.T) {
	w := newMCPWorld(t)
	_, claude, servers := connectorLine(t, w)
	servers = slices.Clone(servers)
	for i := range servers {
		servers[i].Rev = ""
	}
	if err := GuardLaunch(w.cfg, servers, w.repo, claude); !errors.Is(err, ErrMCPGuard) || !strings.Contains(err.Error(), "no recorded identity") {
		t.Errorf("error = %v, want a refusal of a file with no identity", err)
	}
}

// A restored worker keeps the Claude Code folder its record names, also
// when its connector was dropped and it starts with the strict flag: set,
// or unset when the record says none.
func TestClaudeLineBindsARecordedConfigDir(t *testing.T) {
	tier := route.Tier{Model: "sonnet", Effort: "low"}
	for dir, want := range map[string][]string{"/cfg/claude": {"env", "CLAUDE_CONFIG_DIR=/cfg/claude"}, "": {"env", "-u", "CLAUDE_CONFIG_DIR"}} {
		line := claudeLine(route.Profile{Env: map[string]string{claudeConfigEnv: dir}}, tier, "w", briefFile{}, "")
		// The words after env's two unsets of the compact variables.
		if i := slices.Index(line, "env"); i < 0 || !slices.Equal(line[i+5:i+5+len(want)-1], want[1:]) {
			t.Errorf("recorded %q: line %q, want %q", dir, line, want)
		}
	}
	line := claudeLine(route.Profile{}, tier, "w", briefFile{}, "")
	if slices.ContainsFunc(line, func(s string) bool { return strings.Contains(s, claudeConfigEnv) }) {
		t.Errorf("no record of it, yet bound: %q", line)
	}
}

// The launch line runs the qm that made it, by its path, not whichever qm
// PATH finds first.
func TestLaunchRunsThisQM(t *testing.T) {
	prof := route.Profile{MCP: []route.MCPServer{{Name: "mail", Connector: "https://mail.example.com/mcp"}}, MCPAllow: []route.MCPAllow{{ServerURL: "https://mail.example.com/mcp"}}}
	line := claudeLine(prof, route.Tier{Model: "sonnet", Effort: "low"}, "w", briefFile{}, "/opt/qm/bin")
	if !slices.Contains(line, filepath.Join("/opt/qm/bin", "qm")) || slices.Contains(line, "qm") {
		t.Errorf("line %q, want /opt/qm/bin/qm", line)
	}
}
