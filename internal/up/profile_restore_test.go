package up

import (
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
)

// A restored worker's profile takes its plugin folder and its MCP config
// from this qm and the config, never from the decision log alone.
func TestWorkerProfileRestore(t *testing.T) {
	plugin := t.TempDir()
	t.Setenv("QM_WORKER_PLUGIN", plugin)
	step := func(prof route.Profile) Step {
		return Step{Candidate: Candidate{Name: "w-a", Record: &route.Record{Decision: &route.Decision{Profile: &prof}}}}
	}
	p := &Project{ID: "proj-1", Workspace: "ws"}

	t.Run("only this qm's plugin folder", func(t *testing.T) {
		got, warn, err := workerProfile(p, step(route.Profile{PluginDirs: []string{"/old/qm-worker", "/elsewhere/plugin"}}), spawn.Install{}, nil, nil)
		if err != nil || warn != "" {
			t.Fatalf("err %v, warning %q", err, warn)
		}
		if !slices.Equal(got.PluginDirs, []string{plugin}) {
			t.Errorf("plugin folders = %v, want only %s", got.PluginDirs, plugin)
		}
	})
	t.Run("no plugin folder logged", func(t *testing.T) {
		got, _, err := workerProfile(p, step(route.Profile{}), spawn.Install{}, nil, nil)
		if err != nil || !slices.Equal(got.PluginDirs, []string{plugin}) {
			t.Errorf("plugin folders = %v, err %v", got.PluginDirs, err)
		}
	})
	recorded := []route.MCPServer{{Config: "/cfg/a.mcp.json"}, {Name: "mail", Connector: "https://mail.example.com/mcp"}}
	t.Run("recorded servers go through the restore rule", func(t *testing.T) {
		var gotRec []route.MCPServer
		var gotCwd string
		rule := func(prof route.Profile, cwd string) (route.Profile, string) {
			gotRec, gotCwd = prof.MCP, cwd
			prof.MCP, prof.MCPAllow = prof.MCP[:1], nil
			return prof, "its recorded connector mail is not a connector of the config's mcp catalogue: started without it"
		}
		s := step(route.Profile{MCP: recorded, MCPAllow: []route.MCPAllow{{ServerURL: "https://mail.example.com/mcp"}}})
		s.Cwd = "/work/repo"
		got, warn, err := workerProfile(p, s, spawn.Install{}, nil, rule)
		if err != nil || !slices.Equal(gotRec, recorded) || gotCwd != "/work/repo" {
			t.Fatalf("rule got %+v in %q, err %v", gotRec, gotCwd, err)
		}
		if !slices.Equal(got.MCP, recorded[:1]) || got.MCPAllow != nil || !strings.Contains(warn, "connector mail") {
			t.Errorf("MCP %+v allow %+v warning %q: want the rule's answer", got.MCP, got.MCPAllow, warn)
		}
	})
	t.Run("no restore rule: started without MCP servers", func(t *testing.T) {
		got, warn, err := workerProfile(p, step(route.Profile{MCP: recorded}), spawn.Install{}, nil, nil)
		if err != nil || got.MCP != nil || got.MCPAllow != nil || !strings.Contains(warn, "started without MCP servers") {
			t.Errorf("MCP %+v allow %+v warning %q, err %v", got.MCP, got.MCPAllow, warn, err)
		}
	})
	t.Run("unreadable entries are said", func(t *testing.T) {
		rule := func(prof route.Profile, _ string) (route.Profile, string) { return prof, "" }
		got, warn, err := workerProfile(p, step(route.Profile{MCP: recorded[:1], MCPUnread: 2}), spawn.Install{}, nil, rule)
		if err != nil || len(got.MCP) != 1 || !strings.Contains(warn, "2 of its recorded MCP servers could not be read: started without them") {
			t.Errorf("MCP %+v warning %q, err %v", got.MCP, warn, err)
		}
		got, warn, err = workerProfile(p, step(route.Profile{MCPUnread: 1}), spawn.Install{}, nil, rule)
		if err != nil || got.MCP != nil || !strings.Contains(warn, "1 of its recorded MCP servers could not be read") {
			t.Errorf("only unreadable: MCP %+v warning %q, err %v", got.MCP, warn, err)
		}
	})
	t.Run("no MCP logged, no warning, rule not asked", func(t *testing.T) {
		rule := func(prof route.Profile, _ string) (route.Profile, string) {
			t.Error("restore rule asked for a worker without MCP servers")
			return prof, ""
		}
		got, warn, err := workerProfile(p, step(route.Profile{}), spawn.Install{}, nil, rule)
		if err != nil || warn != "" || got.MCP != nil {
			t.Errorf("MCP %+v, warning %q, err %v", got.MCP, warn, err)
		}
	})
}
