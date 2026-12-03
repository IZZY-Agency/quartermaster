package spawn

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// An address path is kept as written: a literal é and its escape %C3%A9 are
// two spellings, so a file switched from one to the other is not the file
// the worker was given (round 4, finding 13).
func TestFileRevKeepsThePathSpelling(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "t.json")
	def := func(path string) string {
		return `{"mcpServers":{"t":{"type":"http","url":"https://t.example.com` + path + `"}}}`
	}
	writeMCP(t, file, def("/caf%C3%A9"))
	a, err := fileRev(file)
	if err != nil {
		t.Fatal(err)
	}
	writeMCP(t, file, def("/café"))
	b, err := fileRev(file)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Error("café and caf%C3%A9 give one identity")
	}
}

// The identity is versioned. A record from before the version (an
// unversioned digest) is accepted by the path rule and stamped again with
// the current one; a current digest that no longer matches drops the server
// (round 4, finding 1).
func TestFileRevIsVersionedAndLegacyRestamps(t *testing.T) {
	w := newMCPWorld(t)
	file := filepath.Join(t.TempDir(), "t.json")
	writeMCP(t, file, `{"mcpServers":{"t":{"type":"http","url":"https://t.example.com/mcp/"}}}`)
	w.cfg.MCP["t"] = config.MCPServer{Config: file}
	rev, err := fileRev(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rev, revVersion+"sha256:") {
		t.Fatalf("rev %q has no version prefix", rev)
	}

	legacy := route.MCPServer{Name: "t", Config: file, Rev: "sha256:0000"}
	got, warn := RestoreMCP(w.cfg, route.Profile{MCP: []route.MCPServer{legacy}}, w.repo)
	if len(got.MCP) != 1 || got.MCP[0].Rev != rev {
		t.Errorf("a legacy digest: kept %v, warning %q; want it kept and stamped %q", got.MCP, warn, rev)
	}

	current := route.MCPServer{Name: "t", Config: file, Rev: revVersion + "sha256:0000"}
	if got, _ := RestoreMCP(w.cfg, route.Profile{MCP: []route.MCPServer{current}}, w.repo); len(got.MCP) != 0 {
		t.Errorf("a current digest that does not match: kept %v", got.MCP)
	}
}

// The launch guard takes only a current identity: a legacy one is for
// qm up's restore, which stamps it.
func TestGuardLaunchRefusesALegacyIdentity(t *testing.T) {
	w := newMCPWorld(t)
	_, claude, servers := connectorLine(t, w)
	for i := range servers {
		if servers[i].Config != "" {
			servers[i].Rev = strings.TrimPrefix(servers[i].Rev, revVersion)
		}
	}
	if err := GuardLaunch(w.cfg, servers, w.repo, claude); err == nil {
		t.Error("a launch line with an unversioned identity was accepted")
	}
}
