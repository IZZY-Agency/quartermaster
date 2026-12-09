package spawn

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// A worker is quiet unless --attended or the config's worker.quiet false says
// otherwise; --quiet forces it over the config. The choice is recorded.
func TestWorkerQuietByFlagAndConfig(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name, cfg string
		flag      *bool // the request's Attended: --attended true, --quiet false
		quiet     bool
	}{
		{"default", `{}`, nil, true},
		{"attended flag", `{}`, &yes, false},
		{"config attended", `{"worker":{"quiet":false}}`, nil, false},
		{"quiet flag over config", `{"worker":{"quiet":false}}`, &no, true},
		{"config quiet", `{"worker":{"quiet":true}}`, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hermetic(t)
			repo := repoWith(t, "README.md")
			l := &fakeLauncher{}
			deps := testDeps(l)
			if err := json.Unmarshal([]byte(tc.cfg), &deps.Config); err != nil {
				t.Fatal(err)
			}
			req := request(t, repo, "docs")
			req.Attended = tc.flag
			res, err := Worker(context.Background(), req, deps)
			if err != nil {
				t.Fatal(err)
			}
			if len(l.specs) != 1 {
				t.Fatalf("launched %d", len(l.specs))
			}
			for _, w := range quietWords {
				if strings.Contains(res.Script, w) != tc.quiet {
					t.Errorf("quiet %v: script has %s = %v", tc.quiet, w, !tc.quiet)
				}
			}
			if got := strings.Contains(res.Script, " "+AttendedEnv+"=1 "); got == tc.quiet {
				t.Errorf("quiet %v: script has %s = %v", tc.quiet, AttendedEnv, got)
			}
			if a := res.Decision.Attended; a == nil || *a == tc.quiet {
				t.Errorf("recorded attended %v, want %v", a, !tc.quiet)
			}
		})
	}
}

// Only agterm quiets a worker: with tmux, or no launcher, nothing changes.
func TestQuietOnlyInAgterm(t *testing.T) {
	for _, tc := range []struct {
		l    launch.Launcher
		want bool
	}{
		{launch.Agterm{}, true},
		{launch.Tmux{}, false},
		{nil, false},
	} {
		if got := QuietIn(tc.l, false); got != tc.want {
			t.Errorf("QuietIn(%T, unattended) = %v, want %v", tc.l, got, tc.want)
		}
		if QuietIn(tc.l, true) {
			t.Errorf("QuietIn(%T, attended) is quiet", tc.l)
		}
	}
}

// quietWords are what a quiet worker's line carries and an attended one's
// does not: agterm's status hooks pointed at true, and Claude Code's
// terminal notification off.
var quietWords = []string{" AGTERM_STATUS_WRAPPER=true ", `"preferredNotifChannel":"notifications_disabled"`}

func TestQuietWorkerLaunchAndResume(t *testing.T) {
	hermetic(t)
	spawnerPath = func() string { return "/usr/bin" }
	p, _ := profileFor(t, "opus", "high", nil)
	tier := route.Tier{Model: "opus", Effort: "high"}
	const id = "00000000-0000-4000-8000-000000000003"
	brief, err := WriteBrief(id, []byte("Do it.\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, quiet := range []bool{true, false} {
		p.Quiet = quiet
		for name, s := range map[string]string{
			"launch": LaunchScript(p, tier, "task-q", id, "/work/q", brief, "/opt/qm/bin"),
			"resume": ResumeScript(p, tier, "task-q", id, "/work/q", "/opt/qm/bin"),
		} {
			for _, w := range quietWords {
				if strings.Contains(s, w) != quiet {
					t.Errorf("quiet %v, %s script: has %s = %v:\n%s", quiet, name, w, !quiet, s)
				}
			}
			// The session's agterm id stays: the worker's own qm and agtermctl need it.
			if strings.Contains(s, "AGTERM_SESSION_ID") {
				t.Errorf("%s script touches AGTERM_SESSION_ID:\n%s", name, s)
			}
		}
	}
}

// fileServerWorld is w with its catalogue's tracker defined in a file, and the
// worker's planned servers for it.
func fileServerWorld(t *testing.T) (*mcpWorld, []route.MCPServer) {
	t.Helper()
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
	return w, p.Servers
}

// In each launch form (no server, a file server through qm mcp-launch, a
// connector with an allowlist) a quiet worker's line carries the wrapper
// variable in the environment qm mcp-launch execs claude with, and the
// notification setting in the settings it passes; an attended one's neither.
// A quiet worker's line passes the launch guard.
func TestQuietInEveryLaunchForm(t *testing.T) {
	tier := route.Tier{Model: "sonnet", Effort: "low"}
	for _, form := range []string{"no server", "file server", "connector"} {
		for _, quiet := range []bool{true, false} {
			var (
				w    *mcpWorld
				prof route.Profile
			)
			switch form {
			case "file server":
				var servers []route.MCPServer
				w, servers = fileServerWorld(t)
				prof = route.Profile{MCP: servers}
			case "connector":
				w = newMCPWorld(t)
				p := guardPasses(t, w, w.repo)
				prof = route.Profile{MCP: p.Servers, MCPAllow: p.Allow, Env: map[string]string{claudeConfigEnv: p.ConfigDir}}
			}
			prof.Quiet = quiet
			line := claudeLine(prof, tier, "w", briefFile{}, "")
			at := slices.Index(line, "claude")
			wrapper := slices.Index(line, quietEnv)
			if quiet != (wrapper > 0 && wrapper < at) {
				t.Errorf("%s, quiet %v: wrapper at %d, claude at %d: %q", form, quiet, wrapper, at, line)
			}
			if launch := slices.Index(line, MCPLaunchCommand); form != "no server" && (launch < 0 || quiet && wrapper > launch) {
				t.Errorf("%s: the wrapper is not in qm mcp-launch's environment: %q", form, line)
			}
			settings := line[slices.Index(line, "--settings")+1]
			if strings.Contains(settings, `"preferredNotifChannel":"notifications_disabled"`) != quiet {
				t.Errorf("%s, quiet %v: settings %s", form, quiet, settings)
			}
			if w == nil {
				continue
			}
			claude := append(slices.Clone(line[at:]), "--session-id", "s", "the first prompt")
			if err := GuardLaunch(w.cfg, prof.MCP, w.repo, claude); err != nil {
				t.Errorf("%s, quiet %v: the launch guard refuses it: %v", form, quiet, err)
			}
		}
	}
}

// The guard takes the notification setting only with the value qm writes.
func TestLaunchGuardNotificationSetting(t *testing.T) {
	for _, tc := range []struct {
		settings string
		ok       bool
	}{
		{`{"preferredNotifChannel":"notifications_disabled"}`, true},
		{`{"preferredNotifChannel":"iterm2"}`, false},
		{`{"preferredNotifChannel":false}`, false},
	} {
		if _, err := launchAllow(tc.settings); (err == nil) != tc.ok {
			t.Errorf("%s: error %v, want ok %v", tc.settings, err, tc.ok)
		}
	}
}
