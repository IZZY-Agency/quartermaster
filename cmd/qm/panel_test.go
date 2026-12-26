package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// dockAgterm is an upAgterm whose windows can show a sidebar panel: docked is
// the file each window shows ("" for none, noFile for a panel that names
// none), rows the page rows in every window's tree. A call that starts with fail or hang fails or hangs, and
// after runs after each call.
type dockAgterm struct {
	term    *upAgterm
	windows []string
	docked  map[string]string
	rows    map[string]string
	unread  string // a window whose tree is not read
	calls   []string
	fail    string
	hang    string
	after   func(call string)
}

const noFile = "?"

func (a *dockAgterm) run(ctx context.Context, bin string, args ...string) ([]byte, error) {
	j := strings.Join(args, " ")
	a.calls = append(a.calls, j)
	if a.after != nil {
		defer a.after(j)
	}
	if a.hang != "" && strings.HasPrefix(j, a.hang) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if a.fail != "" && strings.HasPrefix(j, a.fail) {
		return nil, errors.New("agtermctl: connect failed")
	}
	ok := func(result any) ([]byte, error) {
		return json.Marshal(map[string]any{"ok": true, "result": result})
	}
	window := ""
	if i := slices.Index(args, "--window"); i >= 0 {
		window = args[i+1]
	}
	switch {
	case j == "window list --json":
		var ws []any
		for _, w := range a.windows {
			ws = append(ws, map[string]any{"id": w, "open": true})
		}
		return ok(map[string]any{"windows": ws})
	case strings.HasPrefix(j, "tree --json"):
		if window != "" && window == a.unread {
			return nil, errors.New("agtermctl: window not read")
		}
		raw, err := a.term.run(ctx, bin, args...)
		if err != nil {
			return nil, err
		}
		var res struct {
			Result map[string]map[string]any `json:"result"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, err
		}
		tree := res.Result["tree"]
		if f := a.docked[window]; f == noFile {
			tree["sidebarPanel"] = map[string]any{"id": "P", "state": "failed"}
		} else if f != "" {
			tree["sidebarPanel"] = map[string]any{"file": f, "state": "loaded"}
		}
		ws := tree["workspaces"].([]any)
		for id, file := range a.rows {
			ws = append(ws, map[string]any{"sessions": []any{map[string]any{"id": id, "content": "page", "htmlOverlays": []any{map[string]any{"file": file}}}}})
		}
		tree["workspaces"] = ws
		return ok(res.Result)
	case strings.HasPrefix(j, "sidebar panel open"):
		file := args[slices.Index(args, "--html")+1]
		for _, w := range a.windows {
			if window == "" || w == window {
				a.docked[w] = file
			}
		}
		return ok(map[string]any{})
	case strings.HasPrefix(j, "sidebar panel close"):
		delete(a.docked, window)
		return ok(map[string]any{})
	case strings.HasPrefix(j, "sidebar panel"):
		return ok(map[string]any{})
	}
	return a.term.run(ctx, bin, args...)
}

// did are the panel calls made since the last did, their file left out.
func (a *dockAgterm) did() []string {
	out := []string{}
	for _, c := range a.calls {
		if rest, ok := strings.CutPrefix(c, "sidebar panel "); ok {
			f := strings.Fields(strings.TrimSuffix(rest, " --json"))
			if i := slices.Index(f, "--html"); i >= 0 {
				f = slices.Delete(f, i, i+2)
			}
			out = append(out, strings.Join(f, " "))
		}
	}
	a.calls = nil
	return out
}

// dockMachine is a machine with one project whose coordinator and worker w
// run, each in a tab of agterm's one window.
func dockMachine(t *testing.T) (*upMachine, *dockAgterm) {
	t.Helper()
	m := newUpMachine(t)
	t.Setenv("AGT_SOCKET", "")
	t.Setenv("AGTERM_SOCKET", "")
	p := m.project(t)
	m.worker(t, p, "proj-w")
	m.tabs(t, p, "t-c", "t-w")
	m.term.show("t-c", "t-w")
	swapProcs(t, func() ([]claudecode.Proc, error) {
		return []claudecode.Proc{
			{PID: 4241, PPID: 1, Cmd: "claude --session-id " + upCoordID},
			{PID: 4242, PPID: 1, Cmd: "claude --session-id " + upWorkerID},
		}, nil
	})
	a := &dockAgterm{term: m.term, windows: []string{"win"}, docked: map[string]string{}, rows: map[string]string{}}
	swap(t, &upAgtermCtl, launch.Agterm{Bin: "agtermctl", Run: a.run})
	return m, a
}

func dockPage(t *testing.T) string {
	t.Helper()
	page, _, err := dockPaths()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustQM(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()
	code, out, errs := runQM(args...)
	if code != 0 {
		t.Fatalf("qm %v: exit %d, out %q, err %q", args, code, out, errs)
	}
	return out, errs
}

func wantDid(t *testing.T, a *dockAgterm, want ...string) {
	t.Helper()
	if got := a.did(); !slices.Equal(got, want) && len(got)+len(want) > 0 {
		t.Errorf("panel calls %q, want %q", got, want)
	}
}

// setAge makes file as old as age.
func setAge(t *testing.T, file string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
}

// look is a look that is due, at a page as old as age.
func look(t *testing.T, age time.Duration) error {
	t.Helper()
	page, lock, err := dockPaths()
	if err != nil {
		t.Fatal(err)
	}
	setAge(t, page, age)
	setAge(t, lock, dockGap)
	return refreshDock(context.Background())
}

func mustLook(t *testing.T, age time.Duration) {
	t.Helper()
	if err := look(t, age); err != nil {
		t.Error(err)
	}
}

func TestPanelOpensInEveryWindow(t *testing.T) {
	_, a := dockMachine(t)
	a.windows = []string{"win", "win2", "win3"}
	a.docked["win2"], a.docked["win3"] = "/owner/other.html", noFile
	out, _ := mustQM(t, "panel")
	wantDid(t, a, "open --height 420 --window win", "open --height 420 --window win2", "open --height 420 --window win3")
	if out != "panel shown in 3 window(s)\n" {
		t.Errorf("out %q", out)
	}
	page := dockPage(t)
	for _, want := range []string{
		`data-agterm-target="t-c" title="proj: 1 working"`, `data-agterm-target="t-w" title="proj-w: working, sonnet low, context 36%"`,
		`<span class="cut">w</span>`, "No questions",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %q:\n%s", want, page)
		}
	}
	file, _, _ := dockPaths()
	if es, err := os.ReadDir(filepath.Dir(file)); err != nil || len(es) != 1 {
		t.Errorf("the page is not alone in its folder: %v, %v", es, err)
	}
	if fi, err := os.Stat(filepath.Dir(filepath.Dir(file))); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("folder: %v, %v", fi, err)
	}
}

func TestPanelAgainKeepsAWindowsPanel(t *testing.T) {
	_, a := dockMachine(t)
	mustQM(t, "panel")
	a.did()
	a.windows = []string{"win", "win2"}
	mustQM(t, "panel")
	wantDid(t, a, "reload --window win", "expand --window win", "open --height 420 --window win2")
}

func TestPanelOffClosesQmsAlone(t *testing.T) {
	_, a := dockMachine(t)
	a.windows = []string{"win", "win2", "win3"}
	mustQM(t, "panel")
	a.docked["win2"], a.docked["win3"] = "/owner/other.html", noFile
	a.did()
	out, _ := mustQM(t, "panel", "--off")
	wantDid(t, a, "close --window win")
	if out != "panel closed in 1 window(s)\n" || a.docked["win2"] == "" || a.docked["win3"] == "" {
		t.Errorf("out %q, docked %v", out, a.docked)
	}
	if out, _ = mustQM(t, "panel", "--off"); out != "panel closed in 0 window(s)\n" {
		t.Errorf("out %q", out)
	}
	wantDid(t, a)
}

func TestPanelLookLeavesOtherPanelsAndAClosedOne(t *testing.T) {
	_, a := dockMachine(t)
	mustQM(t, "panel")
	for _, docked := range []string{"/owner/other.html", noFile, ""} {
		a.docked["win"] = docked
		a.did()
		mustLook(t, time.Hour)
		wantDid(t, a)
	}
	// Replaced while the page was being written.
	page, _, _ := dockPaths()
	a.docked["win"] = page
	trees := 0
	a.after = func(c string) {
		if strings.HasPrefix(c, "tree") {
			if trees++; trees == 1 {
				a.docked["win"] = "/owner/other.html"
			}
		}
	}
	mustLook(t, time.Hour)
	if trees != 2 {
		t.Errorf("%d trees read, want one before the page and one before the reload", trees)
	}
	wantDid(t, a)
}

// newQuestion files a question past every command, so that the page's
// content differs.
func newQuestion(t *testing.T) {
	t.Helper()
	var d questions.Draft
	if err := json.Unmarshal([]byte(retryQuestion), &d); err != nil {
		t.Fatal(err)
	}
	projects, err := up.All()
	if err != nil || len(projects) != 1 {
		t.Fatalf("%v, %v", projects, err)
	}
	if _, err := questions.File(projects[0].ID, d, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestPanelReloadsWhenItChangedOrIsOld(t *testing.T) {
	_, a := dockMachine(t)
	mustQM(t, "panel")
	a.did()
	mustLook(t, dockFresh-time.Minute)
	wantDid(t, a)
	mustLook(t, dockFresh)
	wantDid(t, a, "reload --window win")
	page, lock, _ := dockPaths()
	setAge(t, lock, dockGap)
	if err := refreshDock(context.Background()); err != nil {
		t.Error(err)
	}
	wantDid(t, a) // once

	newQuestion(t)
	mustLook(t, dockHold/2)
	wantDid(t, a)
	mustLook(t, dockHold)
	wantDid(t, a, "reload --window win")
	if !dockYoung(page, time.Minute) || !strings.Contains(dockPage(t), "1<span") {
		t.Error("the page was not written again")
	}
}

func TestPanelStandsWhileSharesCross(t *testing.T) {
	const second = "00000000-0000-4000-8000-0000000000a2"
	m, a := dockMachine(t)
	p := loadProject(t, m.root)
	if err := declog.Append(route.Record{
		Time: time.Now().UTC().Add(-time.Hour), Kind: "worker", Name: "proj-v", Cwd: m.root, UpProject: p.ID, ClaudeSession: second,
		Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}, Profile: &route.Profile{Autocompact: 150000}},
	}); err != nil {
		t.Fatal(err)
	}
	swapProcs(t, func() ([]claudecode.Proc, error) {
		return []claudecode.Proc{
			{PID: 4241, PPID: 1, Cmd: "claude --session-id " + upCoordID},
			{PID: 4242, PPID: 1, Cmd: "claude --session-id " + upWorkerID},
			{PID: 4243, PPID: 1, Cmd: "claude --session-id " + second},
		}, nil
	})
	uses := func(id string, tokens int) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(m.claude, "projects", "p", id+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = fmt.Fprintf(f, `{"type":"assistant","isSidechain":false,"timestamp":"2026-11-20T08:06:00Z","message":{"role":"assistant","usage":{"input_tokens":%d}}}`+"\n", tokens)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	first := func() string {
		t.Helper()
		p := dockPage(t)
		if strings.Index(p, "proj-v:") < strings.Index(p, "proj-w:") {
			return "proj-v"
		}
		return "proj-w"
	}
	uses(upWorkerID, 90000)
	uses(second, 91500)
	mustQM(t, "panel")
	a.did()
	if got := first(); got != "proj-v" {
		t.Fatalf("%s is first", got)
	}
	uses(upWorkerID, 93000)
	mustLook(t, dockHold-5*time.Second)
	wantDid(t, a)
	mustLook(t, dockHold)
	wantDid(t, a, "reload --window win")
	if got := first(); got != "proj-w" {
		t.Errorf("%s is first", got)
	}
}

func TestPanelTwoRefreshersMakeOneLook(t *testing.T) {
	_, a := dockMachine(t)
	mustQM(t, "panel")
	a.did()
	nested := false
	a.after = func(string) {
		if nested {
			return
		}
		nested = true
		_, lock, _ := dockPaths()
		setAge(t, lock, time.Hour) // so that the lock alone holds the other one back
		n := len(a.calls)
		if err := refreshDock(context.Background()); err != nil || len(a.calls) != n {
			t.Errorf("a second look while one runs: %v, calls %q", err, a.calls[n:])
		}
	}
	mustLook(t, time.Hour)
	if !nested {
		t.Error("no look was made")
	}
	wantDid(t, a, "reload --window win")
	// And one right after it.
	_, lock, _ := dockPaths()
	setAge(t, lock, 0)
	if err := refreshDock(context.Background()); err != nil || len(a.calls) != 0 {
		t.Errorf("%v, calls %q", err, a.calls)
	}
}

func TestPanelQuestionsLine(t *testing.T) {
	m, a := dockMachine(t)
	mustQM(t, "panel")
	id := up.ProjectID(m.root)
	row, err := pagePath(id)
	if err != nil {
		t.Fatal(err)
	}
	a.rows["ROW-Q"] = row
	t.Setenv("QM_PROJECT_ID", id)
	mustQM(t, "ask", askFile(t, retryQuestion))
	mustLook(t, dockHold)
	page := dockPage(t)
	for _, want := range []string{`1<span class="wide"> question</span>`, "says block", `<button class="ask" type="button" data-agterm="session.select" data-agterm-target="ROW-Q"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q:\n%s", want, page)
		}
	}
	qs, _ := questions.List(id)
	if len(qs) != 1 {
		t.Fatalf("questions %v", qs)
	}
	if strings.Contains(page, qs[0].Title) {
		t.Error("the question's text is in the panel")
	}
	mustQM(t, "questions", "withdraw", qs[0].ID, "--why", "settled")
	mustLook(t, dockHold)
	if !strings.Contains(dockPage(t), "No questions") {
		t.Error("the withdrawn question is still counted")
	}
}

// Each command that changes what the panel shows starts a look, and none
// waits for it: not when the start hangs, nor when it fails (as startDock
// says nothing then).
func TestPanelLookIsStartedAndNotWaitedFor(t *testing.T) {
	m, a := dockMachine(t)
	mustQM(t, "panel")
	a.did()
	id := up.ProjectID(m.root)
	t.Setenv("QM_PROJECT_ID", id)
	old := launchWorker
	t.Cleanup(func() { launchWorker = old })
	launchWorker = func(context.Context, spawn.WorkerRequest, spawn.Deps) (spawn.Result, error) {
		return spawn.Result{Ref: launch.SessionRef{Launcher: "agterm", ID: "t-n", Name: "n"}}, nil
	}
	brief := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(brief, []byte("Do it."), 0o600); err != nil {
		t.Fatal(err)
	}
	var starts atomic.Int32
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	starters := map[string]func(){"hangs": func() { starts.Add(1); <-hang }, "fails": func() { starts.Add(1) }}
	question := func() string {
		t.Helper()
		before, _ := questions.List(id)
		newQuestion(t)
		qs, _ := questions.List(id)
		for _, q := range qs {
			if !slices.ContainsFunc(before, func(b questions.Question) bool { return b.ID == q.ID }) {
				return q.ID
			}
		}
		t.Fatal("no new question")
		return ""
	}
	for name, start := range starters {
		for _, c := range []struct {
			name string
			args []string
		}{
			{"up", []string{"up", "--yes"}},
			{"spawn", []string{"spawn", "worker", "--brief", brief, "--type", "fix", "--size", "S", "--hint", "sonnet/low", "--name", "n", "--cwd", m.root}},
			{"ask", []string{"ask", askFile(t, retryQuestion)}},
			{"answer", []string{"answer", question(), "--note", "yes"}},
			{"withdraw", []string{"questions", "withdraw", question(), "--why", "settled"}},
			{"up done", []string{"up", "done", "proj-w"}},
			{"down", []string{"down", "--yes"}},
		} {
			m.tabs(t, m.project(t), "t-c", "t-w") // as it was before the last command
			swap(t, &startDock, start)
			starts.Store(0)
			began := time.Now()
			code, out, errs := runQM(c.args...)
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("%s, a start that %s: took %v", c.name, name, took)
			}
			if code != 0 || starts.Load() != 1 {
				t.Errorf("%s, a start that %s: exit %d, %d starts, out %q, err %q", c.name, name, code, starts.Load(), out, errs)
			}
		}
	}
	wantDid(t, a)
	starts.Store(0)
	mustQM(t, "up", "--yes", "--dry-run")
	if starts.Load() != 0 {
		t.Error("a dry run started a look")
	}
}

func TestPanelLookIsStartedByFinish(t *testing.T) {
	newFinishMachine(t)
	var starts atomic.Int32
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	swap(t, &startDock, func() { starts.Add(1); <-hang })
	mustQM(t, "finish", "w1")
	if starts.Load() != 1 {
		t.Errorf("%d looks started", starts.Load())
	}
}

// The coordinator starts in qm's place once qm is done: a look before that
// would find it not running, and hold the next one back.
func TestPanelNoLookBeforeTheCoordinatorRunsHere(t *testing.T) {
	m, execd := hereMachine(t)
	m.project(t)
	swap(t, &startDock, func() { t.Error("a look was started") })
	mustQM(t, "up", "--here", "--yes")
	if len(*execd) != 1 {
		t.Errorf("exec %q", *execd)
	}
}

func TestPanelLookIsStartedByTheWatch(t *testing.T) {
	_, a := dockMachine(t)
	mustQM(t, "panel")
	a.did()
	var starts atomic.Int32
	swap(t, &startDock, func() { starts.Add(1) })
	turnHook(t, "turn-start", "UserPromptSubmit")
	fakeClock(t, func(n int) {
		if n == 1 {
			turnHook(t, "turn-stop", "Stop")
		}
	})
	mustQM(t, "watch", "--silent", "100000h", "--interval", "1s")
	if starts.Load() < 2 {
		t.Errorf("%d looks started, want one a check", starts.Load())
	}
	wantDid(t, a)
	mustLook(t, dockHold)
	if !strings.Contains(dockPage(t), "proj-w: stopped") {
		t.Errorf("the panel does not say the worker stopped:\n%s", dockPage(t))
	}
}

func TestPanelLeavesOutAProjectThatDoesNotRun(t *testing.T) {
	_, a := dockMachine(t)
	liveWorker(t) // the worker alone
	mustQM(t, "panel")
	a.did()
	if page := dockPage(t); !strings.Contains(page, "No project is running") || strings.Contains(page, "proj-w") {
		t.Error(page)
	}
	// A process list that cannot be read says nothing: the page stays.
	before := dockPage(t)
	swapProcs(t, func() ([]claudecode.Proc, error) { return nil, errors.New("no ps") })
	if err := look(t, time.Hour); err == nil {
		t.Error("no error")
	}
	wantDid(t, a)
	if dockPage(t) != before {
		t.Error("the page was written again")
	}
}

func TestPanelShowsTheRestBesideWhatIsBroken(t *testing.T) {
	m, _ := dockMachine(t)
	mustQM(t, "panel")
	if strings.Contains(dockPage(t), "unreadable") {
		t.Error(dockPage(t))
	}
	state, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	log, err := declog.Path()
	if err != nil {
		t.Fatal(err)
	}
	qdir, err := questions.EnsureDir(up.ProjectID(m.root))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "spawning"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		filepath.Join(state, "projects", "broken-00000000.json"),
		filepath.Join(state, "spawning", "00000000-0000-4000-8000-0000000000ff.json"),
		filepath.Join(qdir, "q-1.json"),
		log,
	} {
		w, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = w.WriteString("{broken\n")
		if err := errors.Join(err, w.Close()); err != nil {
			t.Fatal(err)
		}
	}
	mustLook(t, dockHold)
	if page := dockPage(t); !strings.Contains(page, ">4 unreadable</p>") || !strings.Contains(page, "proj-w: working") {
		t.Error(page)
	}
}

// A decision log that cannot be read takes none of the projects with it. The
// workers it records are not there to be read.
func TestPanelShowsTheProjectsWithoutTheDecisionLog(t *testing.T) {
	dockMachine(t)
	mustQM(t, "panel")
	log, err := declog.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.RemoveAll(log), os.MkdirAll(log, 0o700)); err != nil {
		t.Fatal(err)
	}
	mustLook(t, dockHold)
	if page := dockPage(t); !strings.Contains(page, ">1 unreadable</p>") || !strings.Contains(page, `title="proj: no workers"`) {
		t.Error(page)
	}
}

// agterm takes a unique prefix of an id, so a tab that was closed could name
// another session.
func TestPanelRowOfATabThatIsGoneIsText(t *testing.T) {
	m, a := dockMachine(t)
	m.tabs(t, loadProject(t, m.root), "t-c", "t-w")
	delete(m.term.open, "t-w")
	m.term.show("t-w-2")
	mustQM(t, "panel")
	page := dockPage(t)
	if !strings.Contains(page, `<div class="w" title="proj-w: working`) || strings.Contains(page, `data-agterm-target="t-w`) {
		t.Error(page)
	}
	if !strings.Contains(page, `data-agterm-target="t-c"`) {
		t.Error("the coordinator's row is no button")
	}
	a.did()
}

// The refresher ends at its time with everything it started, whatever it
// waits for: the real start, the test binary being qm, and commands that hang
// with a child of their own.
func TestPanelRefresherEndsAtItsTime(t *testing.T) {
	const hang = `sleep 300 & echo $$ $! >>"$PIDS"; wait`
	for name, c := range map[string]struct{ agtermctl, ps string }{
		"agtermctl": {agtermctl: hang},
		"process listing": {
			agtermctl: `case "$*" in
"window list --json") echo '{"ok":true,"result":{"windows":[{"id":"win","open":true}]}}';;
*) echo '{"ok":true,"result":{"tree":{"sidebarPanel":{"state":"loaded","file":"'"$PAGE"'"}}}}';;
esac`,
			ps: hang,
		},
	} {
		t.Run(name, func(t *testing.T) {
			dockMachine(t)
			mustQM(t, "panel")
			page, lock, _ := dockPaths()
			setAge(t, page, time.Hour)
			setAge(t, lock, time.Hour)
			bin := t.TempDir()
			pids := filepath.Join(bin, "pids")
			for cmd, body := range map[string]string{"agtermctl": c.agtermctl, "ps": c.ps} {
				if body == "" {
					continue
				}
				if err := os.WriteFile(filepath.Join(bin, cmd), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			t.Setenv("PIDS", pids)
			t.Setenv("PAGE", page)
			t.Setenv("QM_TEST_AS_QM", "2s")
			startDockRefresher()
			var started []int
			waitUntil(t, "the command that hangs to start", func() bool {
				b, _ := os.ReadFile(pids)
				started = nil
				for _, f := range strings.Fields(string(b)) {
					pid, _ := strconv.Atoi(f)
					started = append(started, pid)
				}
				return len(started) == 2
			})
			// The session is the refresher's own, which the starter asks for,
			// and so is its group.
			group, err := syscall.Getpgid(started[0])
			if err != nil {
				t.Fatal(err)
			}
			if group == syscall.Getpgrp() {
				t.Fatal("the refresher is in this process's group")
			}
			if session, err := sessionOf(started[0]); err != nil || session != group {
				t.Errorf("the refresher leads no session of its own: session %d, group %d, %v", session, group, err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-group, syscall.SIGKILL) })
			waitUntil(t, "the refresher and what it started to end", func() bool {
				return errors.Is(syscall.Kill(-group, 0), syscall.ESRCH)
			})
		})
	}
}

// The starter reads nothing of the panel: a page folder that blocks on read
// holds no command. The looking is the refresher's, before it tries its lock,
// so where qm panel was never run it does nothing and makes nothing.
func TestPanelStarterOnlyStarts(t *testing.T) {
	dockMachine(t)
	if err := refreshDock(t.Context()); err != nil {
		t.Errorf("a look before qm panel was run: %v", err)
	}
	_, lock, err := dockPaths()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Dir(lock)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the look made the panel's folder: %v", err)
	}
	release := make(chan struct{})
	swap(t, &dockLstat, func(string) (fs.FileInfo, error) { <-release; return nil, fs.ErrNotExist })
	t.Cleanup(func() { close(release) })
	t.Setenv("QM_TEST_AS_QM", "2s")
	done := make(chan struct{})
	go func() {
		defer close(done)
		startDockRefresher()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the start reads the panel")
	}
}

// The refresher takes with it what a command it ran left behind, whether the
// look succeeded or failed.
func TestPanelRefresherLeavesNothingBehind(t *testing.T) {
	const leave = `sleep 300 </dev/null >/dev/null 2>&1 & echo $! >>"$PIDS"
`
	for name, answer := range map[string]string{
		"a look that succeeds": `case "$*" in
"window list --json") echo '{"ok":true,"result":{"windows":[{"id":"win","open":true}]}}';;
*) echo '{"ok":true,"result":{"tree":{"sidebarPanel":{"state":"loaded","file":"'"$PAGE"'"}}}}';;
esac`,
		"a look that fails": `echo '{"ok":false,"error":"no"}'; exit 1`,
	} {
		t.Run(name, func(t *testing.T) {
			dockMachine(t)
			mustQM(t, "panel")
			page, lock, _ := dockPaths()
			setAge(t, page, time.Hour)
			setAge(t, lock, time.Hour)
			bin := t.TempDir()
			pids := filepath.Join(bin, "pids")
			if err := os.WriteFile(filepath.Join(bin, "agtermctl"), []byte("#!/bin/sh\n"+leave+answer+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			t.Setenv("PIDS", pids)
			t.Setenv("PAGE", page)
			// Its deadline is past the test's own: only its end can do it.
			t.Setenv("QM_TEST_AS_QM", "5m")
			left := func() (out []int) {
				b, _ := os.ReadFile(pids)
				for _, f := range strings.Fields(string(b)) {
					pid, _ := strconv.Atoi(f)
					out = append(out, pid)
				}
				return out
			}
			t.Cleanup(func() {
				for _, pid := range left() {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})
			startDockRefresher()
			waitUntil(t, "what the refresher's commands left behind to end", func() bool {
				all := left()
				return len(all) > 0 && !slices.ContainsFunc(all, func(pid int) bool {
					return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
				})
			})
		})
	}
}

// Leading a process group does not make it the refresher's: run by hand in a
// pipeline it can lead one it shares with other commands. Without a session of
// its own it signals nothing, at its end or at its deadline.
func TestPanelRefresherSignalsOnlyItsOwnSession(t *testing.T) {
	const asLeader = "QM_TEST_GROUP_LEADER"
	if os.Getenv(asLeader) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), asLeader+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	if sid, err := sessionOf(0); err != nil || sid == os.Getpid() || syscall.Getpgrp() != os.Getpid() {
		t.Fatalf("want a group leader that leads no session: session %d, %v", sid, err)
	}
	var signals atomic.Int32
	swap(t, &dockKill, func() { signals.Add(1) })
	_, a := dockMachine(t)
	mustQM(t, "panel")
	page, lock, err := dockPaths()
	if err != nil {
		t.Fatal(err)
	}
	for _, hang := range []string{"", "tree"} {
		a.hang = hang
		if hang != "" {
			swap(t, &dockTimeout, 100*time.Millisecond)
		}
		setAge(t, page, time.Hour)
		setAge(t, lock, time.Hour)
		a.calls = nil
		code, _, errs := runQM("panel", dockRefresh)
		if code != 0 || len(a.calls) == 0 {
			t.Errorf("hang %q: exit %d, %q, calls %q", hang, code, errs, a.calls)
		}
	}
	if n := signals.Load(); n != 0 {
		t.Errorf("%d signals to a group that is not the refresher's alone", n)
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited too long for %s", what)
}

func TestPanelIsBounded(t *testing.T) {
	_, a := dockMachine(t)
	mustQM(t, "panel")
	swap(t, &dockTimeout, 50*time.Millisecond)
	for _, hang := range []string{"window list", "tree", "sidebar panel"} {
		a.hang = hang
		if code, _, errs := runQM("panel"); code != 1 || !strings.Contains(errs, "not done in time") {
			t.Errorf("%s: exit %d, %q", hang, code, errs)
		}
	}
	// One window not read: the others are still served.
	a.hang, a.unread, a.windows = "", "bad", []string{"bad", "win"}
	a.did()
	if err := look(t, time.Hour); err == nil {
		t.Error("the window not read is not said")
	}
	wantDid(t, a, "reload --window win")
}

func TestPanelWithoutAgterm(t *testing.T) {
	dockMachine(t)
	swap(t, &upAgtermCtl, launch.Agterm{Bin: "agtermctl", Run: func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("agtermctl: not found")
	}})
	if code, out, errs := runQM("panel"); code != 1 || out != "" || !strings.Contains(errs, "not found") {
		t.Errorf("exit %d, %q, %q", code, out, errs)
	}
}

func TestPanelUsage(t *testing.T) {
	for _, args := range [][]string{{"panel", "on"}, {"panel", "--on"}} {
		if code, _, errs := runQM(args...); code != 2 || !strings.Contains(errs, "usage:") {
			t.Errorf("%v: %d %q", args, code, errs)
		}
	}
}
