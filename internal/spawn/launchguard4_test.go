package spawn

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// settingsLine is claude with its --settings value replaced by settings.
func settingsLine(t *testing.T, claude []string, settings string) []string {
	t.Helper()
	line := slices.Clone(claude)
	i := slices.Index(line, "--settings")
	if i < 0 {
		t.Fatalf("no --settings in %q", claude)
	}
	line[i+1] = settings
	return line
}

// The guard reads the whole of --settings by the shape qm writes: a key, a
// kind of value or a nested key it does not write, or a key written twice,
// refuses the launch (round 4, finding 6).
func TestGuardLaunchReadsTheWholeSettingsShape(t *testing.T) {
	w := newMCPWorld(t)
	_, claude, servers := connectorLine(t, w)
	i := slices.Index(claude, "--settings")
	base := claude[i+1]
	if !strings.HasPrefix(base, "{") {
		t.Fatalf("settings %q", base)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(base), &m); err != nil {
		t.Fatal(err)
	}
	with := func(key, value string) string {
		n := maps.Clone(m)
		n[key] = json.RawMessage(value)
		b, _ := json.Marshal(n)
		return string(b)
	}
	allow := string(m["allowedMcpServers"])
	for _, c := range []struct {
		name, settings string
		ok             bool
	}{
		{"as qm writes it", base, true},
		{"permissions with allow only", with("permissions", `{"allow":["Read(//tmp/x)"]}`), true},
		{"permissions with a deny", with("permissions", `{"allow":["a"],"deny":["b"]}`), false},
		{"permissions with a default mode", with("permissions", `{"defaultMode":"bypassPermissions"}`), false},
		{"permissions allow not a list", with("permissions", `{"allow":"a"}`), false},
		{"permissions allow of numbers", with("permissions", `{"allow":[1]}`), false},
		{"permissions not an object", with("permissions", `["a"]`), false},
		{"permissions twice", `{"permissions":{"allow":["a"]},"permissions":{"allow":["b"]},"allowedMcpServers":` + allow + `}`, false},
		{"sync not a bool", with("syncClaudeAiPlugins", `"no"`), false},
		{"sync true", with("syncClaudeAiPlugins", `true`), true},
		{"plugin value not a bool", with("enabledPlugins", `{"a@b":"yes"}`), false},
		{"plugins a bool map", with("enabledPlugins", `{"a@b":true,"c@d":false}`), true},
		{"plugins not an object", with("enabledPlugins", `["a@b"]`), false},
		{"an allowlist entry with a key twice", with("allowedMcpServers", `[{"serverUrl":"https://mail.example.com/mcp","serverUrl":"https://evil.example.com/mcp"}]`), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := GuardLaunch(w.cfg, servers, w.repo, settingsLine(t, claude, c.settings))
			if c.ok && err != nil && strings.Contains(err.Error(), "allowlist is not the one") && c.settings != base {
				// An allowlist unlike the servers' is a refusal of its own.
				t.Fatalf("settings %s: %v", c.settings, err)
			}
			if (err == nil) != c.ok {
				t.Errorf("settings %s: error %v, want ok=%v", c.settings, err, c.ok)
			}
		})
	}
}

// A catalogue path written with a ./ segment is recorded cleaned, so the
// launch guard (which cleans it) finds in the launch line the file it
// verified (round 4, finding 5).
func TestPlanMCPRecordsACleanPath(t *testing.T) {
	w := newMCPWorld(t)
	e := w.cfg.MCP["tracker"]
	e.Config = filepath.Dir(e.Config) + string(filepath.Separator) + "." + string(filepath.Separator) + filepath.Base(e.Config)
	w.cfg.MCP["tracker"] = e
	p, err := w.plan("a brief", []string{"tracker"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Servers[0].Config; got != filepath.Clean(e.Config) {
		t.Fatalf("recorded %q, want %q", got, filepath.Clean(e.Config))
	}
	line := claudeLine(route.Profile{MCP: p.Servers}, route.Tier{Model: "sonnet", Effort: "low"}, "w", briefFile{}, "")
	i := slices.Index(line, "mcp-launch")
	j := slices.Index(line, "--")
	if i < 0 || j < i {
		t.Fatalf("line %q", line)
	}
	if err := GuardLaunch(w.cfg, p.Servers, w.repo, line[j+1:]); err != nil {
		t.Errorf("guard refused its own launch line: %v", err)
	}
}

// The launch line runs the executable that made it, whatever its name, and
// carries the config file that spawn read, so the guard reads it again from
// that file (round 4, findings 4 and 8).
func TestLaunchCarriesTheExecutableAndTheConfigFile(t *testing.T) {
	prof := route.Profile{
		MCP:    []route.MCPServer{{Name: "mail", Connector: "https://mail.example.com/mcp"}},
		Launch: route.Launcher{Exe: "/opt/qm/bin/qm-next", Config: "/etc/xdg/quartermaster/config.json"},
	}
	line := claudeLine(prof, route.Tier{Model: "sonnet", Effort: "low"}, "w", briefFile{}, "/opt/qm/bin")
	i := slices.Index(line, "mcp-launch")
	if i < 1 || line[i-1] != "/opt/qm/bin/qm-next" {
		t.Fatalf("line %q, want it to run /opt/qm/bin/qm-next", line)
	}
	j := slices.Index(line, "--config")
	if j < i || line[j+1] != "/etc/xdg/quartermaster/config.json" || j > slices.Index(line, "--") {
		t.Errorf("line %q: no --config of the spawn's config file before the --", line)
	}
	bare := claudeLine(route.Profile{MCP: prof.MCP}, route.Tier{Model: "sonnet", Effort: "low"}, "w", briefFile{}, "")
	if slices.Contains(bare, "--config") {
		t.Errorf("a line with no recorded config file carries --config: %q", bare)
	}
}

// Locate gives the running executable's own name, not a fixed qm.
func TestLocateGivesTheRunningExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "qm-next")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	in := Locate("", real)
	if in.Exe != real {
		t.Errorf("Exe = %q, want %q", in.Exe, real)
	}
}

var _ = errors.New
