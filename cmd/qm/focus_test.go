package main

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

const upOtherID = "00000000-0000-4000-8000-0000000000a2"

// upList is the name of the list of the project of the up tests.
const upList = "qm: proj"

// listMachine is a project whose coordinator is in tab t-c and whose workers
// w1 and w2 are in the tabs t-1 and t-2, all open.
func listMachine(t *testing.T) (*upMachine, up.Project) {
	t.Helper()
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w1")
	if err := declog.Append(route.Record{
		Time: time.Now().UTC().Add(-time.Hour), Kind: "worker", Name: "w2", Cwd: m.root,
		UpProject: p.ID, ClaudeSession: upOtherID,
		Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
	}); err != nil {
		t.Fatal(err)
	}
	p.Sessions = map[string]launch.SessionRef{
		upCoordID:  {Launcher: "agterm", ID: "t-c"},
		upWorkerID: {Launcher: "agterm", ID: "t-1"},
		upOtherID:  {Launcher: "agterm", ID: "t-2"},
	}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	m.term.showIdle("t-c", "t-1", "t-2")
	return m, p
}

// listed is the sorted members agterm lists of the project's list in window,
// the open ones; nil when it has none.
func (m *upMachine) listed(window string) []string {
	ids := slices.DeleteFunc(slices.Clone(m.term.lists[window][upList]), func(id string) bool { return !m.term.inWindow(window, id) })
	slices.Sort(ids)
	return ids
}

func (m *upMachine) setList(window string, ids ...string) {
	if m.term.lists == nil {
		m.term.lists = map[string]map[string][]string{}
	}
	m.term.lists[window] = map[string][]string{upList: ids}
}

func wantList(t *testing.T, m *upMachine, window string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := m.listed(window); !slices.Equal(got, want) {
		t.Errorf("list of %s: %q, want %q (calls %q)", window, got, want, m.term.listCalls())
	}
}

// neverShown fails when qm changed what a sidebar shows.
func neverShown(t *testing.T, m *upMachine) {
	t.Helper()
	for _, c := range m.term.listCalls() {
		if strings.HasPrefix(c, "sidebar projection show") || strings.HasPrefix(c, "sidebar mode") {
			t.Errorf("qm changed the sidebar by itself: %q", c)
		}
	}
}

func sidebarNotes(out string) []string {
	return slices.DeleteFunc(strings.Split(out, "\n"), func(l string) bool { return !strings.Contains(l, "sidebar list") })
}

// listNow keeps the project's list, as every command does.
func listNow(t *testing.T, p up.Project) {
	t.Helper()
	if _, err := listProject(context.Background(), upAgtermCtl, p.ID); err != nil {
		t.Fatal(err)
	}
}

// noCalls is an agterm that fails the test on any call.
func noCalls(t *testing.T) launch.Agterm {
	return launch.Agterm{Bin: "agtermctl", Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		t.Errorf("agterm was called: %q", args)
		return nil, errors.New("not to be called")
	}}
}

func TestProjectionName(t *testing.T) {
	long := strings.Repeat("é", 70)
	for _, c := range []struct {
		p    up.Project
		want string
	}{
		{up.Project{ID: "proj-1", Workspace: "proj"}, "qm: proj"},
		{up.Project{ID: "proj-1"}, "qm: proj-1"},
		// agterm's limit of 64 characters, the prefix counted.
		{up.Project{Workspace: long}, "qm: " + strings.Repeat("é", 60)},
	} {
		if got := projectionName(c.p); got != c.want {
			t.Errorf("%+v: %q, want %q", c.p, got, c.want)
		}
	}
}

func TestUpKeepsTheProjectList(t *testing.T) {
	m := newUpMachine(t)
	m.term.showNew = true
	m.worker(t, m.project(t), "w1")
	code, out, errs := runQM("up", "--yes")
	if code != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errs)
	}
	p := loadProject(t, m.root)
	wantList(t, m, "win", p.Sessions[upCoordID].ID, p.Sessions[upWorkerID].ID)
	neverShown(t, m)
}

func TestUpDoneTakesTheWorkerOffTheList(t *testing.T) {
	m, p := listMachine(t)
	listNow(t, p)
	code, out, errs := runQM("up", "done", "w1", "--keep-open")
	if code != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errs)
	}
	wantList(t, m, "win", "t-c", "t-2")
	neverShown(t, m)
}

// A tab that is closed, or in another window than the coordinator's, is not a
// member: agterm would refuse the whole set. The list follows a coordinator
// tab that moved to another window.
func TestListHoldsTheCoordinatorsWindowOnly(t *testing.T) {
	m, p := listMachine(t)
	delete(m.term.open, "t-1")
	delete(m.term.open, "t-2")
	m.term.elsewhere = []string{"t-2"}
	listNow(t, p)
	wantList(t, m, "win", "t-c")

	delete(m.term.open, "t-c")
	m.term.elsewhere = []string{"t-2", "t-c"}
	listNow(t, p)
	wantList(t, m, "win2", "t-2", "t-c")
	if _, ok := m.term.lists["win"][upList]; ok {
		t.Error("the window the coordinator left keeps the list")
	}
}

// Without the coordinator's tab there is no window to keep the list in: none
// is made, and the one qm made goes.
func TestListWithoutTheCoordinatorsTab(t *testing.T) {
	m, p := listMachine(t)
	delete(m.term.open, "t-c")
	listNow(t, p)
	if c := m.term.listCalls(); len(c) != 0 {
		t.Errorf("calls %q", c)
	}
	m.term.show("t-c")
	listNow(t, p)
	delete(m.term.open, "t-c")
	listNow(t, p)
	if _, ok := m.term.lists["win"][upList]; ok {
		t.Errorf("the list stayed: %q", m.term.listCalls())
	}
}

// A list under qm's name for the project is qm's, whoever set it: it is
// replaced, and qm down deletes it. A list of any other name is not.
func TestListUnderQmsNameIsReplaced(t *testing.T) {
	m, p := listMachine(t)
	m.term.show("t-own")
	m.setList("win", "t-own")
	m.term.lists["win"]["proj"] = []string{"t-own"}
	listNow(t, p)
	wantList(t, m, "win", "t-c", "t-1", "t-2")

	m.term.lists["win"][upList] = []string{"t-own"}
	if code, out, errs := runQM("down", "--yes", "--keep-open"); code != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errs)
	}
	if _, ok := m.term.lists["win"][upList]; ok {
		t.Errorf("the list stayed: %q", m.term.listCalls())
	}
	if got := m.term.lists["win"]["proj"]; !slices.Equal(got, []string{"t-own"}) {
		t.Errorf("another list was changed: %q", got)
	}
}

// A set agterm applied but did not answer in time needs no repair: the next
// pass reads the list as it is, and sets it when it holds something else.
func TestListAfterAnAppliedSetThatTimedOut(t *testing.T) {
	m, p := listMachine(t)
	late := true
	ctl := launch.Agterm{Bin: "agtermctl", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		out, err := m.term.run(ctx, bin, args...)
		if late && args[0] == "sidebar" && args[2] == "set" {
			late = false
			return nil, context.DeadlineExceeded
		}
		return out, err
	}}
	if _, err := listProject(context.Background(), ctl, p.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	wantList(t, m, "win", "t-c", "t-1", "t-2")
	window, err := listProject(context.Background(), ctl, p.ID)
	if err != nil || window != "win" {
		t.Fatalf("window %q, err %v", window, err)
	}
	if c := m.term.listCalls(); len(c) != 1 {
		t.Errorf("set again though nothing changed: %q", c)
	}
	delete(m.term.open, "t-2")
	m.term.lists["win"][upList] = []string{"t-c"}
	late = true
	if _, err := listProject(context.Background(), ctl, p.ID); err == nil {
		t.Fatal("no timeout")
	}
	listNow(t, p)
	wantList(t, m, "win", "t-c", "t-1")
}

// Reading the windows, the set and the delete share one deadline: an agterm
// that hangs holds a pass no longer.
func TestListGivesUpOnAHungAgterm(t *testing.T) {
	for _, hung := range []string{"tree", "set", "delete"} {
		m, p := listMachine(t)
		if hung == "delete" {
			listNow(t, p)
			p.DownAt = time.Now()
			if err := up.Save(p); err != nil {
				t.Fatal(err)
			}
		}
		swap(t, &projectionTimeout, 100*time.Millisecond)
		ctl := launch.Agterm{Bin: "agtermctl", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
			if hung == "tree" && args[0] == "tree" || args[0] == "sidebar" && args[2] == hung {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(10 * time.Second):
					return nil, errors.New("never cancelled")
				}
			}
			return m.term.run(ctx, bin, args...)
		}}
		start := time.Now()
		_, err := listProject(context.Background(), ctl, p.ID)
		if took := time.Since(start); err == nil || took > 5*time.Second {
			t.Errorf("%s: took %v, err %v", hung, took, err)
		}
	}
}

// The coordinator's window not read is a failure to try again later, not a
// list that is gone.
func TestListWithTheCoordinatorsWindowUnread(t *testing.T) {
	m, p := listMachine(t)
	listNow(t, p)
	m.term.unread, m.term.elsewhere = "win", []string{"t-x"}
	if _, err := listProject(context.Background(), upAgtermCtl, p.ID); !errors.Is(err, errUnlisted) {
		t.Errorf("err %v", err)
	}
	wantList(t, m, "win", "t-c", "t-1", "t-2")
}

// Switched off, qm asks agterm nothing: a list already set stays.
func TestListSwitchedOffLater(t *testing.T) {
	_, p := listMachine(t)
	listNow(t, p)
	writeConfig(t, `{"up":{"projection":false}}`)
	for _, down := range []bool{false, true} {
		if down {
			p.DownAt = time.Now()
			if err := up.Save(p); err != nil {
				t.Fatal(err)
			}
		}
		if window, err := listProject(context.Background(), noCalls(t), p.ID); err != nil || window != "" {
			t.Errorf("window %q, err %v", window, err)
		}
	}
}

// The tree lists each list's members: one that holds what it should is not
// set again, so a check of qm watch with nothing new only reads. A list lost
// with a closed window is set by the next pass.
func TestListIsSetOnlyWhenItChanged(t *testing.T) {
	m, p := listMachine(t)
	listNow(t, p)
	listNow(t, p)
	if c := m.term.listCalls(); len(c) != 1 {
		t.Errorf("calls %q", c)
	}
	delete(m.term.lists, "win")
	listNow(t, p)
	wantList(t, m, "win", "t-c", "t-1", "t-2")
}

// A tmux coordinator has no list and qm asks agterm nothing, whatever tab a
// worker was given and though the coordinator was under agterm before.
func TestListOfATmuxProject(t *testing.T) {
	_, p := listMachine(t)
	listNow(t, p)
	p.Sessions[upCoordID] = launch.SessionRef{Launcher: "tmux", ID: "@4", Name: "proj-coord"}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	for _, down := range []bool{false, true} {
		if down {
			p.DownAt = time.Now()
			if err := up.Save(p); err != nil {
				t.Fatal(err)
			}
		}
		if window, err := listProject(context.Background(), noCalls(t), p.ID); err != nil || window != "" {
			t.Errorf("window %q, err %v", window, err)
		}
	}
}

func TestListSwitchedOff(t *testing.T) {
	m, _ := listMachine(t)
	writeConfig(t, `{"up":{"projection":false}}`)
	for _, args := range [][]string{{"up", "--yes"}, {"up", "done", "w1", "--keep-open"}, {"down", "--yes", "--keep-open"}} {
		if code, out, errs := runQM(args...); code != 0 {
			t.Fatalf("%q: exit %d, out %q, err %q", args, code, out, errs)
		}
	}
	if c := m.term.listCalls(); len(c) != 0 {
		t.Errorf("calls %q", c)
	}
}

func TestListOldAgterm(t *testing.T) {
	m, _ := listMachine(t)
	m.term.failList = exec.Command("sh", "-c", "exit 64").Run()
	code, out, errs := runQM("up", "done", "w1", "--keep-open")
	if n := sidebarNotes(out + errs); code != 0 || len(n) != 1 || !strings.Contains(n[0], "update agterm") {
		t.Errorf("exit %d, notes %q, out %q, err %q", code, n, out, errs)
	}
}

// The list goes before the first tab is closed: a qm down run by the
// coordinator ends with its own tab.
func TestDownDeletesTheList(t *testing.T) {
	for _, args := range [][]string{{"down", "--yes"}, {"down", "--keep-open"}} {
		m, p := listMachine(t)
		listNow(t, p)
		code, out, errs := runQM(args...)
		if code != 0 {
			t.Fatalf("%q: exit %d, out %q, err %q", args, code, out, errs)
		}
		if _, ok := m.term.lists["win"][upList]; ok {
			t.Errorf("%q: the list is still there: %q", args, m.term.calls)
		}
		at := func(prefix string) int {
			return slices.IndexFunc(m.term.calls, func(c string) bool { return strings.HasPrefix(c, prefix) })
		}
		if closed := at("session close"); closed >= 0 && at("sidebar projection delete") > closed {
			t.Errorf("%q: a tab was closed before the list was deleted: %q", args, m.term.calls)
		}
	}
}

func TestFinishTakesTheWorkerOffTheList(t *testing.T) {
	m := newFinishMachine(t)
	m.term.show("t-c")
	listNow(t, loadProject(t, m.root))
	wantList(t, m.upMachine, "win", "t-c", "t-w")
	code, out, errs := runQM("finish", "w1")
	if code != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errs)
	}
	wantList(t, m.upMachine, "win", "t-c")
}

func TestSpawnWorkerAddsTheWorkerToTheList(t *testing.T) {
	m, p := listMachine(t)
	t.Setenv("QM_PROJECT_ID", p.ID)
	t.Setenv("CLAUDE_PID", "")
	swap(t, &sessionOfCaller, func() string { return upCoordID })
	swap(t, &launchWorker, func(_ context.Context, req spawn.WorkerRequest, _ spawn.Deps) (spawn.Result, error) {
		if err := declog.Append(route.Record{
			Time: time.Now().UTC(), Kind: "worker", Name: req.Name, Cwd: req.Cwd, UpProject: p.ID,
			ClaudeSession: "00000000-0000-4000-8000-0000000000a3", TermLauncher: "agterm", TermID: "t-3",
			Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
		}); err != nil {
			t.Fatal(err)
		}
		m.term.show("t-3")
		return spawn.Result{Ref: launch.SessionRef{Launcher: "agterm", ID: "t-3", Name: req.Name}}, nil
	})
	brief := routeFile(t, t.TempDir(), "brief.md", "Fix the typo in the readme.\n")
	code, out, errs := runQM("spawn", "worker", "--brief", brief, "--type", "docs", "--size", "S", "--hint", "sonnet/low", "--name", "w3", "--cwd", routeRepo(t))
	if code != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errs)
	}
	wantList(t, m, "win", "t-c", "t-1", "t-2", "t-3")
	neverShown(t, m)
}

// The watch brings back a list lost with a closed window, and says a failure
// once, which ends no watch.
func TestWatchKeepsTheList(t *testing.T) {
	m, _ := listMachine(t)
	swapProcs(t, func() ([]claudecode.Proc, error) {
		return []claudecode.Proc{
			{PID: 4242, PPID: 1, Cmd: "claude --session-id " + upWorkerID},
			{PID: 4243, PPID: 1, Cmd: "claude --session-id " + upOtherID},
		}, nil
	})
	polls := 0
	fakeClock(t, func(n int) {
		polls++
		if n == 1 {
			delete(m.term.lists, "win")
		}
	})
	code, out, errs := runQM("watch", "--silent", "100000h", "--interval", "1s", "--timeout", "3s")
	if code != 0 || len(sidebarNotes(out+errs)) != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errs)
	}
	wantList(t, m, "win", "t-c", "t-1", "t-2")
	neverShown(t, m)

	m.term.lists, m.term.failList = nil, exec.Command("sh", "-c", "exit 64").Run()
	polls, m.term.calls = 0, nil
	code, out, errs = runQM("watch", "--silent", "100000h", "--interval", "1s", "--timeout", "3s")
	if n := sidebarNotes(out + errs); code != 0 || len(n) != 1 || polls < 2 || !strings.Contains(out, "timeout") {
		t.Errorf("exit %d, polls %d, notes %q, out %q, err %q", code, polls, n, out, errs)
	}
	// Left alone for a while after a failure, as a tab is after a failed tint.
	if c := m.term.listCalls(); len(c) != 1 {
		t.Errorf("tried again at once: %q", c)
	}
}

func TestFocusShowsTheProjectList(t *testing.T) {
	for env, socket := range map[string]string{"AGTERM_SESSION_ID": "AGTERM_SOCKET", "AGT_SESSION_ID": "AGT_SOCKET"} {
		m, _ := listMachine(t)
		t.Setenv("AGT_SESSION_ID", "")
		t.Setenv("AGT_SOCKET", "")
		t.Setenv("AGTERM_SOCKET", "")
		t.Setenv(socket, "/tmp/other.sock")
		t.Setenv(env, "t-1")
		code, out, errs := runQM("focus")
		if code != 0 || m.term.shown["win"] != upList {
			t.Fatalf("%s: exit %d, shown %v, out %q, err %q", env, code, m.term.shown, out, errs)
		}
		// Set first: the list is there though no other command made it.
		wantList(t, m, "win", "t-c", "t-1", "t-2")
		// Every call reaches the agterm the command runs in.
		for _, c := range m.term.calls {
			if !strings.Contains(c, "--socket /tmp/other.sock") {
				t.Errorf("%s: %q", env, c)
			}
		}
		code, out, errs = runQM("focus", "--off")
		if code != 0 || len(m.term.shown) != 0 || !hasCall(m.term.calls, "sidebar mode tree --window win --json") {
			t.Errorf("%s --off: exit %d, shown %v, out %q, err %q", env, code, m.term.shown, out, errs)
		}
	}
}

func TestFocusRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*testing.T, *upMachine)
		args []string
		code int
		say  string
	}{
		"outside agterm":     {set: func(t *testing.T, _ *upMachine) { t.Setenv("AGTERM_SESSION_ID", "") }, code: 1, say: "not inside agterm"},
		"off outside agterm": {set: func(t *testing.T, _ *upMachine) { t.Setenv("AGTERM_SESSION_ID", "") }, args: []string{"--off"}, code: 1, say: "not inside agterm"},
		"no project": {set: func(t *testing.T, _ *upMachine) {
			dir := t.TempDir()
			swap(t, &upWorkDir, func() (string, error) { return dir, nil })
		}, code: 1, say: "no project"},
		"switched off": {set: func(t *testing.T, _ *upMachine) { writeConfig(t, `{"up":{"projection":false}}`) }, code: 1, say: "is off"},
		"another window": {set: func(t *testing.T, m *upMachine) {
			m.term.elsewhere = []string{"t-x"}
			t.Setenv("AGTERM_SESSION_ID", "t-x")
		}, code: 1, say: "coordinator"},
		"unknown argument": {args: []string{"now"}, code: 2, say: "usage"},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := listMachine(t)
			t.Setenv("AGT_SESSION_ID", "")
			t.Setenv("AGTERM_SESSION_ID", "t-1")
			if c.set != nil {
				c.set(t, m)
			}
			code, out, errs := runQM(append([]string{"focus"}, c.args...)...)
			if code != c.code || !strings.Contains(out+errs, c.say) || len(m.term.shown) != 0 {
				t.Errorf("exit %d, shown %v, out %q, err %q", code, m.term.shown, out, errs)
			}
		})
	}
}
