package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
)

// The decision line says "attended" for an attended worker, nothing more
// for a quiet one or a decision that records no choice.
func TestDecisionLineAttended(t *testing.T) {
	yes, no := true, false
	d := route.Decision{Tier: route.Tier{Model: "opus", Effort: "high"}, Row: "risk", Reasons: []string{"a"}}
	for _, tc := range []struct {
		attended *bool
		want     string
	}{
		{nil, "opus/high (row risk): a"},
		{&no, "opus/high (row risk): a"},
		{&yes, "opus/high (row risk, attended): a"},
	} {
		d.Attended = tc.attended
		if got := decisionLine(d); got != tc.want {
			t.Errorf("attended %v: %q, want %q", tc.attended, got, tc.want)
		}
	}
}

// qm route worker takes --attended and --quiet as qm spawn worker does, the
// config's worker.quiet as the default, and shows the choice.
func TestRouteWorkerAttended(t *testing.T) {
	for _, tc := range []struct {
		name, cfg string
		args      []string
		attended  bool
	}{
		{"default quiet", "", nil, false},
		{"--attended", "", []string{"--attended"}, true},
		{"config attended", `{"worker":{"quiet":false}}`, nil, true},
		{"--quiet over config", `{"worker":{"quiet":false}}`, []string{"--quiet"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routeHermetic(t)
			if tc.cfg != "" {
				path, err := config.Path()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			brief := routeFile(t, t.TempDir(), "brief.md", "Fix a typo in the README.\n")
			base := []string{"route", "worker", "--brief", brief, "--type", "docs", "--size", "S", "--repo", t.TempDir()}
			var out, errOut bytes.Buffer
			if code := run(append(append(base, tc.args...), "--json"), &out, &errOut); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errOut.String())
			}
			var d route.Decision
			if err := json.Unmarshal(out.Bytes(), &d); err != nil {
				t.Fatal(err)
			}
			if d.Attended == nil || *d.Attended != tc.attended {
				t.Errorf("attended %v, want %v: %s", d.Attended, tc.attended, out.String())
			}
			out.Reset()
			if code := run(append(base, tc.args...), &out, &errOut); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errOut.String())
			}
			if line, _, _ := strings.Cut(out.String(), "\n"); strings.Contains(line, "attended") != tc.attended {
				t.Errorf("line %q, want attended shown: %v", out.String(), tc.attended)
			}
		})
	}
}

// --attended and --quiet together are a usage error, in both commands.
func TestAttendedAndQuietTogether(t *testing.T) {
	routeHermetic(t)
	brief := routeFile(t, t.TempDir(), "brief.md", "Fix a typo in the README.\n")
	for _, cmd := range [][]string{
		{"route", "worker", "--repo", t.TempDir()},
		{"spawn", "worker", "--hint", "sonnet/low", "--cwd", t.TempDir(), "--dry-run"},
	} {
		args := append(slices.Clone(cmd), "--brief", brief, "--type", "docs", "--size", "S", "--attended", "--quiet")
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "--attended") {
			t.Errorf("%s: exit %d, stderr %q", strings.Join(cmd[:2], " "), code, errOut.String())
		}
	}
}

// seenCalls are the agtermctl session seen calls among calls, by target.
func seenCalls(calls []string) []string {
	var out []string
	for _, c := range calls {
		if strings.HasPrefix(c, "session seen ") {
			out = append(out, c)
		}
	}
	return out
}

// qm watch clears the unseen count of a quiet worker's row at each look,
// never the coordinator's; a worker that is attended keeps its count.
func TestWatchClearsTheCountOfQuietWorkers(t *testing.T) {
	m := watched(t)
	liveWorker(t)
	fakeClock(t, nil)
	code, out, errs := runQM("watch", "--silent", "100000h", "--timeout", "3s", "--interval", "1s")
	got := seenCalls(m.term.calls)
	if code != 0 || len(got) < 2 {
		t.Fatalf("exit %d, seen calls %q (want one each look), out %q, err %q", code, got, out, errs)
	}
	for _, c := range got {
		if c != "session seen --target t-w --json" {
			t.Errorf("seen call %q: only the worker's row t-w", c)
		}
	}
}

func TestWatchLeavesTheCountOfAttendedWorkers(t *testing.T) {
	m := watched(t)
	liveWorker(t)
	fakeClock(t, nil)
	path, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// The worker's Record has no choice: the config's default decides.
	if err := os.WriteFile(path, []byte(`{"worker":{"quiet":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runQM("watch", "--silent", "100000h", "--timeout", "3s", "--interval", "1s")
	if got := seenCalls(m.term.calls); code != 0 || len(got) != 0 {
		t.Errorf("exit %d, seen calls %q, out %q, err %q", code, got, out, errs)
	}
}

// A failing agterm never fails the watch nor shows in its output.
func TestWatchIgnoresAFailedClear(t *testing.T) {
	m := watched(t)
	liveWorker(t)
	fakeClock(t, nil)
	tried := 0
	swap(t, &upAgtermCtl, launch.Agterm{Bin: "agtermctl", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		if len(args) > 1 && args[0] == "session" && args[1] == "seen" {
			tried++
			return nil, errors.New("agterm is not answering")
		}
		return m.term.run(ctx, bin, args...)
	}})
	code, out, errs := runQM("watch", "--silent", "100000h", "--timeout", "3s", "--interval", "1s")
	if code != 0 || tried == 0 || strings.Contains(out+errs, "not answering") {
		t.Errorf("exit %d, tried %d, out %q, err %q", code, tried, out, errs)
	}
}

// The count is cleared only where the worker still runs: not in a tab that
// now runs another session, one that runs no claude, or one split into
// panes (the count is the whole tab's).
func TestWatchClearsOnlyATabTheWorkerRuns(t *testing.T) {
	for name, set := range map[string]func(m *upMachine){
		"another session": func(m *upMachine) {
			m.term.fg["t-w"] = []string{"claude", "--resume", "00000000-0000-4000-8000-00000000beef"}
		},
		"a shell": func(m *upMachine) { m.term.fg["t-w"] = []string{"zsh"} },
		"split":   func(m *upMachine) { m.term.split = map[string]bool{"t-w": true} },
	} {
		m := watched(t)
		liveWorker(t)
		fakeClock(t, nil)
		set(m)
		code, out, errs := runQM("watch", "--silent", "100000h", "--timeout", "3s", "--interval", "1s")
		if got := seenCalls(m.term.calls); code != 0 || len(got) != 0 {
			t.Errorf("%s: exit %d, seen calls %q, out %q, err %q", name, code, got, out, errs)
		}
	}
}

// qm route worker --type review shows the choice too.
func TestRouteReviewWorkerAttended(t *testing.T) {
	routeHermetic(t)
	stubCodex(t, "exit 1\n")
	repo := routeRepo(t)
	brief := routeFile(t, t.TempDir(), "brief.md", "Review the notes file.\n")
	var out, errOut bytes.Buffer
	if code := run([]string{"route", "worker", "--brief", brief, "--type", "review", "--size", "S", "--repo", repo, "--attended"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), ", attended)") {
		t.Errorf("line %q does not say attended", out.String())
	}
}

// qm route worker and qm spawn worker --dry-run say, in a line of their own,
// which kind of worker they start and what it means, with the flag that
// gives the other kind.
func TestWorkerKindLine(t *testing.T) {
	routeHermetic(t)
	for _, k := range []string{"QM_PROJECT_ID", "QM_WORKSPACE", "AGTERM_SESSION_ID", "TMUX", "CLAUDE_PID"} {
		t.Setenv(k, "")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
	brief := routeFile(t, t.TempDir(), "brief.md", "Fix a typo in the README.\n")
	for _, cmd := range [][]string{
		{"route", "worker", "--repo", t.TempDir()},
		{"spawn", "worker", "--hint", "sonnet/low", "--name", "typo", "--cwd", routeRepo(t), "--dry-run"},
	} {
		for _, tc := range []struct {
			flag, want, other string
		}{
			{"--attended", "attended: ", "--quiet"},
			{"--quiet", "quiet: ", "--attended"},
		} {
			args := append(slices.Clone(cmd), "--brief", brief, "--type", "docs", "--size", "S", tc.flag)
			var out, errOut bytes.Buffer
			if code := run(args, &out, &errOut); code != 0 {
				t.Fatalf("%s %s: exit %d, stderr %q", cmd[0], tc.flag, code, errOut.String())
			}
			var line string
			for l := range strings.Lines(out.String()) {
				if strings.HasPrefix(l, tc.want) {
					line = l
				}
			}
			if line == "" || !strings.Contains(line, tc.other) || !strings.Contains(line, "agterm") {
				t.Errorf("%s %s: no %q line naming %s and agterm:\n%s", cmd[0], tc.flag, tc.want, tc.other, out.String())
			}
		}
	}
}

// The line of a started worker says its kind as well.
func TestReportStartedSaysTheKind(t *testing.T) {
	yes := true
	var out, errOut bytes.Buffer
	res := spawn.Result{Ref: launch.SessionRef{Launcher: "agterm", ID: "s1", Name: "qm-w"}}
	res.Decision = route.Decision{Tier: route.Tier{Model: "opus", Effort: "high"}, Row: "risk", Attended: &yes}
	if err := reportStarted(res, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nattended: ") {
		t.Errorf("output:\n%s", out.String())
	}
}
