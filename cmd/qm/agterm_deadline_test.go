package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// Every agtermctl call ends: qm spawn worker, qm up and qm down return from an
// agterm that does not answer, and say so.

const noAnswerText = "agterm did not answer in 0.05 s"

// shortAgterm shortens the bounds of the agtermctl calls.
func shortAgterm(t *testing.T) {
	t.Helper()
	swap(t, &launch.CallDeadline, 50*time.Millisecond)
	swap(t, &tintTimeout, 50*time.Millisecond)
	swap(t, &projectionTimeout, 50*time.Millisecond)
}

// returns runs qm and fails when it has not returned long after its calls'
// bounds.
func returns(t *testing.T, args ...string) (code int, all string) {
	t.Helper()
	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- run(args, &out, &errb) }()
	select {
	case code = <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("qm %s did not return", strings.Join(args, " "))
	}
	return code, out.String() + errb.String()
}

func every(string) bool { return true }

func starting(prefix string) func(string) bool {
	return func(call string) bool { return strings.HasPrefix(call, prefix) }
}

// count is how many of the recorded calls start with prefix.
func count(calls []string, prefix string) int {
	return len(slices.DeleteFunc(slices.Clone(calls), func(c string) bool { return !strings.HasPrefix(c, prefix) }))
}

// downed is a project with a coordinator and one worker, each in a tab.
func downed(t *testing.T) (*upMachine, up.Project) {
	t.Helper()
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w1")
	p.Sessions = map[string]launch.SessionRef{
		upCoordID:  {Launcher: "agterm", ID: "t-c"},
		upWorkerID: {Launcher: "agterm", ID: "t-w"},
	}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	return m, p
}

// The real runner against an agtermctl that opens the tab and answers
// nothing: the worker's Record is logged as maybe started, its script kept.
func TestSpawnWorkerReturnsFromASilentAgterm(t *testing.T) {
	routeHermetic(t)
	shortAgterm(t)
	// Long enough for a new script to start and write before it is ended.
	launch.CallDeadline = 2 * time.Second
	dir := t.TempDir()
	opened := filepath.Join(dir, "opened")
	script := "#!/bin/sh\nif [ \"$1 $2\" = \"session new\" ]; then echo tab >> '" + opened + "'; fi\nexec sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "agtermctl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AGTERM_SESSION_ID", "S-SELF")
	t.Setenv("AGTERM_SOCKET", "")
	t.Setenv("TMUX", "")
	t.Setenv("CLAUDE_PID", "")
	t.Setenv("QM_PROJECT_ID", "")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
	swap(t, &sessionOfCaller, func() string { return "" })
	repo := routeRepo(t)
	claude := os.Getenv("CLAUDE_CONFIG_DIR")
	(&upMachine{root: repo}).fixture(t, "claude.json", filepath.Join(claude, ".claude.json"))
	brief := routeFile(t, t.TempDir(), "brief.md", "Fix the typo in the readme.\n")
	code, all := returns(t, "spawn", "worker", "--brief", brief, "--type", "docs", "--size", "S", "--hint", "sonnet/low", "--name", "w1", "--cwd", repo)
	if code == 0 || strings.Count(all, "agterm did not answer in 2 s") != 1 || !strings.Contains(all, "the session may have started") {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if b, err := os.ReadFile(opened); string(b) != "tab\n" {
		t.Errorf("tabs opened %q (%v), want one", b, err)
	}
	var kept []route.Record
	for _, r := range routeLogged(t) {
		if r.Kind == "worker" && r.BaseName == "w1" {
			kept = append(kept, r)
		}
	}
	if len(kept) != 1 || kept[0].ClaudeSession == "" || !strings.HasPrefix(kept[0].Detail, spawn.DetailMaybeStarted) || kept[0].TermID != "" {
		t.Fatalf("worker Records %+v, want one maybe started, with no tab", kept)
	}
	if _, err := os.Stat(strings.TrimPrefix(kept[0].Detail, spawn.DetailMaybeStarted)); err != nil {
		t.Errorf("its launch script: %v", err)
	}
}

func TestUpStartReturnsFromASilentAgterm(t *testing.T) {
	m := newUpMachine(t)
	shortAgterm(t)
	m.term.never = every
	code, all := returns(t, "up", "--", "--permission-mode", "acceptEdits")
	if code == 0 || strings.Count(all, noAnswerText) != 1 {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if n := count(m.term.calls, "session new"); n != 1 {
		t.Errorf("%d session new: %v", n, m.term.calls)
	}
}

func TestUpRestoreReturnsFromASilentAgterm(t *testing.T) {
	m, _ := downed(t)
	shortAgterm(t)
	m.term.never = starting("session new")
	code, all := returns(t, "up", "--yes")
	if code == 0 || !strings.Contains(all, noAnswerText) {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if n := count(m.term.calls, "session new"); n != 2 {
		t.Errorf("%d session new, want one for each session: %v", n, m.term.calls)
	}
}

// With no listing the recorded tabs could not be checked: nothing is started
// for their sessions, the plan and each step say so, and the tabs stay
// recorded.
func TestUpRestoreHoldsTabsAgtermDoesNotList(t *testing.T) {
	m, _ := downed(t)
	shortAgterm(t)
	m.term.never = every
	code, all := returns(t, "up", "--yes")
	for _, want := range []string{
		"its tab (agterm t-c) could not be checked", "its tab (agterm t-w) could not be checked",
		noAnswerText, "nothing was started", "File > Open Window", "qm up --here",
		"the coordinator is not started",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("want %q in:\n%s", want, all)
		}
	}
	if code == 0 || strings.Contains(all, "the coordinator will start") {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if n := count(m.term.calls, "session new"); n != 0 {
		t.Errorf("%d session new, want none: %v", n, m.term.calls)
	}
	p := loadProject(t, m.root)
	if p.Sessions[upCoordID].ID != "t-c" || p.Sessions[upWorkerID].ID != "t-w" {
		t.Errorf("sessions %+v", p.Sessions)
	}
}

// The line is typed and the answer lost: no new tab, no second typing, and
// each step says whether Claude started in its tab.
func TestUpReuseTypedThenSilent(t *testing.T) {
	m, _ := downed(t)
	shortAgterm(t)
	m.term.showIdle("t-c", "t-w")
	m.term.lost = starting("session type")
	code, all := returns(t, "up", "--yes")
	if code == 0 || !strings.Contains(all, noAnswerText) || !strings.Contains(all, "may have received the launch line") {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if typed, opened := count(m.term.calls, "session type"), count(m.term.calls, "session new"); typed != 2 || opened != 0 {
		t.Errorf("typed %d, opened %d: %v", typed, opened, m.term.calls)
	}
	for _, id := range []string{"t-c", "t-w"} {
		if !strings.Contains(m.term.typed[id], "/bin/sh ") {
			t.Errorf("tab %s holds %q, want the launch line", id, m.term.typed[id])
		}
	}
	if n := strings.Count(all, "claude did not start there"); n != 2 {
		t.Errorf("%d steps say claude did not start, want 2:\n%s", n, all)
	}
	p := loadProject(t, m.root)
	if p.Sessions[upCoordID].ID != "t-c" || p.Sessions[upWorkerID].ID != "t-w" {
		t.Errorf("sessions %+v", p.Sessions)
	}
}

// A tab is opened and its answer lost: it is not opened again in this run.
func TestUpRestoreOpenedThenSilent(t *testing.T) {
	m, _ := downed(t)
	shortAgterm(t)
	m.term.showNew = true
	m.term.lost = starting("session new")
	code, all := returns(t, "up", "--yes")
	if code == 0 || !strings.Contains(all, noAnswerText) || !strings.Contains(all, "may have started") {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if n := count(m.term.calls, "session new"); n != 2 {
		t.Errorf("%d session new: %v", n, m.term.calls)
	}
	// The sessions run in those tabs: the next qm up opens no other.
	m.term.lost, m.term.calls = nil, nil
	m.runs(t, upCoordID, upWorkerID)
	if code, all = returns(t, "up", "--yes"); code != 0 || count(m.term.calls, "session new")+count(m.term.calls, "session type") != 0 {
		t.Errorf("again: exit %d, calls %v:\n%s", code, m.term.calls, all)
	}
}

// A first start whose tab opens and whose answer is lost is one coordinator,
// which the next qm up leaves once it runs.
func TestUpStartOpenedThenSilent(t *testing.T) {
	m := newUpMachine(t)
	shortAgterm(t)
	m.term.showNew = true
	m.term.lost = starting("session new")
	code, all := returns(t, "up", "--", "--permission-mode", "acceptEdits")
	if code == 0 || strings.Count(all, noAnswerText) != 1 || !strings.Contains(all, "may have started") {
		t.Errorf("exit %d:\n%s", code, all)
	}
	id := loadProject(t, m.root).Coordinator.ID
	m.term.lost, m.term.calls = nil, nil
	m.runs(t, id)
	if code, all = returns(t, "up", "--yes"); code != 0 || count(m.term.calls, "session new") != 0 {
		t.Errorf("again: exit %d, calls %v:\n%s", code, m.term.calls, all)
	}
}

// runs makes Claude sessions ids run, as their launch lines would.
func (m *upMachine) runs(t *testing.T, ids ...string) {
	t.Helper()
	dir := filepath.Join(m.claude, "sessions")
	var procs []claudecode.Proc
	for i, id := range ids {
		pid := 600 + i
		b, err := json.Marshal(map[string]any{"pid": pid, "sessionId": id, "cwd": m.root})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(pid)+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		procs = append(procs, claudecode.Proc{PID: pid, PPID: 1, Cmd: "claude --resume " + id})
	}
	swapProcs(t, func() ([]claudecode.Proc, error) { return procs, nil })
}

// The tab is pinned and the answer lost: it stays recorded, with a warning,
// and the next qm up pins the live one again.
func TestUpPinnedThenSilent(t *testing.T) {
	m, _ := downed(t)
	shortAgterm(t)
	m.term.lost = starting("session restore")
	code, all := returns(t, "up", "--yes")
	if code != 0 || !strings.Contains(all, "restore pin failed") || !strings.Contains(all, noAnswerText) {
		t.Errorf("exit %d:\n%s", code, all)
	}
	p := loadProject(t, m.root)
	if p.Sessions[upCoordID].ID == "" || p.Sessions[upWorkerID].ID == "" {
		t.Errorf("sessions %+v", p.Sessions)
	}
	if opened := count(m.term.calls, "session new"); opened != 2 {
		t.Errorf("%d session new: %v", opened, m.term.calls)
	}
}

// A refused tab is replaced by a new one and then closed: a close whose answer
// is lost warns, and is not tried again.
func TestUpStaleTabClosedThenSilent(t *testing.T) {
	m, _ := downed(t)
	shortAgterm(t)
	m.term.showIdle("t-c", "t-w")
	m.term.refuse = true
	m.term.lost = starting("session close")
	code, all := returns(t, "up", "--yes")
	if code != 0 || !strings.Contains(all, noAnswerText) {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if closed, opened := count(m.term.calls, "session close"), count(m.term.calls, "session new"); closed != 2 || opened != 2 {
		t.Errorf("closed %d, opened %d: %v", closed, opened, m.term.calls)
	}
}

func TestUpAdoptReturnsFromASilentAgterm(t *testing.T) {
	for _, performed := range []bool{false, true} {
		m := newLaterMachine(t)
		shortAgterm(t)
		swap(t, &upDetectTimeout, 2*time.Second)
		var pins []string
		answers := m.agterm.run
		swap(t, &upAgtermCtl, launch.Agterm{Bin: "agtermctl", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
			call := strings.Join(args, " ")
			if strings.HasPrefix(call, "session restore") {
				pins = append(pins, call)
				if performed {
					if _, err := answers(ctx, bin, args...); err != nil {
						return nil, err
					}
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return answers(ctx, bin, args...)
		}})
		m.live(t, 414, adoptSideID, "side", "claude")
		swap(t, &upTerminal, func() bool { return true })
		swap(t, &upStdin, io.Reader(strings.NewReader("a\ny\n")))
		code, all := returns(t, "up", "--adopt")
		if code != 0 || len(pins) == 0 || strings.Count(all, noAnswerText) != len(pins) || !strings.Contains(all, "not pinned") {
			t.Errorf("performed %v: exit %d, pins %v:\n%s", performed, code, pins, all)
		}
		if p := loadProject(t, m.root); len(p.Sessions) < 2 {
			t.Errorf("performed %v: nothing adopted: %+v", performed, p.Sessions)
		}
	}
}

func TestDownReturnsFromASilentAgterm(t *testing.T) {
	m, _ := downed(t)
	shortAgterm(t)
	m.term.showIdle("t-c", "t-w")
	m.term.never = every
	code, all := returns(t, "down", "--yes")
	if code == 0 || !strings.Contains(all, noAnswerText) {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if n := count(m.term.calls, "session close"); n != 0 {
		t.Errorf("closed with no listing: %v", m.term.calls)
	}
	if p := loadProject(t, m.root); len(p.Sessions) != 2 {
		t.Errorf("forgotten: %+v", p.Sessions)
	}
}

// The tab closes and the answer is lost: it stays recorded, and the next qm
// down finds it gone, closing nothing twice.
func TestDownClosedThenSilent(t *testing.T) {
	m, _ := downed(t)
	shortAgterm(t)
	m.term.showIdle("t-c", "t-w")
	m.term.lost = starting("session close")
	code, all := returns(t, "down", "--yes")
	if code == 0 || strings.Count(all, noAnswerText) != 2 {
		t.Errorf("exit %d:\n%s", code, all)
	}
	if p := loadProject(t, m.root); len(p.Sessions) != 2 || count(m.term.calls, "session close") != 2 {
		t.Errorf("sessions %+v, calls %v", p.Sessions, m.term.calls)
	}
	m.term.lost, m.term.calls = nil, nil
	if code, all = returns(t, "down", "--yes"); code != 0 {
		t.Errorf("again: exit %d:\n%s", code, all)
	}
	if p := loadProject(t, m.root); len(p.Sessions) != 0 || count(m.term.calls, "session close") != 0 {
		t.Errorf("again: sessions %+v, calls %v", p.Sessions, m.term.calls)
	}
}
