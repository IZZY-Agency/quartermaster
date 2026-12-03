package hooks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	qstore "github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

const gateCoordinator = "coord-session"

// gateProject saves a project whose coordinator is gateCoordinator, sets the
// coordinator's environment and makes the workers read return rows.
func gateProject(t *testing.T, rows []watch.Row) up.Project {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := up.Project{ID: up.ProjectID(root), Root: root, Workspace: "shop", Coordinator: up.Session{ID: gateCoordinator, Name: "shop-coord"}}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QM_PROJECT_ID", p.ID)
	useWorkers(t, func(context.Context, string, time.Duration) (watch.Snapshot, error) {
		return watch.Snapshot{Rows: rows}, nil
	})
	return p
}

func useWorkers(t *testing.T, f func(context.Context, string, time.Duration) (watch.Snapshot, error)) {
	t.Helper()
	old := ProjectWorkers
	ProjectWorkers = f
	t.Cleanup(func() { ProjectWorkers = old })
}

func gateStop(active bool) map[string]any {
	return map[string]any{"session_id": gateCoordinator, "hook_event_name": "Stop", "stop_hook_active": active}
}

func registerWatch(t *testing.T, p up.Project, names ...string) {
	t.Helper()
	state, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := watch.Register(state, p.ID, names)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reg.Release)
}

var (
	working = watch.Row{Name: "shop-alpha", Base: "alpha", State: watch.Working}
	waiting = watch.Row{Name: "shop-beta", Base: "beta", State: watch.Waiting}
	silent  = watch.Row{Name: "shop-gamma", Base: "gamma", State: watch.Silent}
	stopped = watch.Row{Name: "shop-delta", Base: "delta", State: watch.Stopped}
)

func wantBlock(t *testing.T, out []byte, contains ...string) {
	t.Helper()
	o := decode(t, out)
	if o.Decision != "block" {
		t.Fatalf("got %s, want a block", out)
	}
	for _, s := range contains {
		if !strings.Contains(o.Reason, s) {
			t.Errorf("reason %q lacks %q", o.Reason, s)
		}
	}
}

func TestWatchGateBlocksWithAnUnwatchedWorker(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working, waiting, silent, stopped})
	out := fireInput(t, cfg, "watch-gate", gateStop(false))
	wantBlock(t, out, "3 workers", "qm watch", "background")
	if strings.Count(decode(t, out).Reason, ".") != 1 {
		t.Errorf("reason %q should be one sentence", decode(t, out).Reason)
	}
}

func TestWatchGateOneWorker(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	wantBlock(t, fireInput(t, cfg, "watch-gate", gateStop(false)), "1 worker ")
}

func TestWatchGateLetsThroughWithAProjectWatch(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, []watch.Row{working})
	registerWatch(t, p)
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateByNameCoversOnlyThatWorker(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, []watch.Row{working, waiting})
	registerWatch(t, p, "alpha")
	wantBlock(t, fireInput(t, cfg, "watch-gate", gateStop(false)), "1 worker ")
	registerWatch(t, p, "shop-beta")
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("both covered by name: got %s, want pass", out)
	}
}

func TestWatchGateByNameWithPrefix(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, []watch.Row{{Name: "shop-zeta", State: watch.Working}})
	registerWatch(t, p, "zeta")
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateIgnoresAnotherProjectsWatch(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	state, _ := paths.StateDir()
	reg, err := watch.Register(state, "someone-else", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Release()
	wantBlock(t, fireInput(t, cfg, "watch-gate", gateStop(false)), "qm watch")
}

func TestWatchGateNothingToWaitFor(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{stopped, {Name: "shop-old", State: watch.Gone}})
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateOnceInARow(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	if out := fireInput(t, cfg, "watch-gate", gateStop(true)); len(out) != 0 {
		t.Errorf("stop_hook_active: got %s, want pass", out)
	}
}

func TestWatchGateOnlyForTheCoordinator(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	other := gateStop(false)
	other["session_id"] = "some-other-session"
	if out := fireInput(t, cfg, "watch-gate", other); len(out) != 0 {
		t.Errorf("another session: got %s, want pass", out)
	}
	t.Setenv("QM_ROLE", "worker")
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("a worker's session: got %s, want pass", out)
	}
}

func TestWatchGateOutsideAProject(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	t.Setenv("QM_PROJECT_ID", "")
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("no project: got %s, want pass", out)
	}
	t.Setenv("QM_PROJECT_ID", "no-such-project")
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("unknown project: got %s, want pass", out)
	}
}

func TestWatchGateUnreadableState(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, []watch.Row{working})
	useWorkers(t, func(context.Context, string, time.Duration) (watch.Snapshot, error) {
		return watch.Snapshot{}, errors.New("no process list")
	})
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("workers unreadable: got %s, want pass", out)
	}
	useWorkers(t, func(context.Context, string, time.Duration) (watch.Snapshot, error) {
		return watch.Snapshot{Rows: []watch.Row{working}, Note: "ps failed"}, nil
	})
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("states unknown: got %s, want pass", out)
	}
	// A project file that is not JSON.
	state, _ := paths.StateDir()
	if err := os.WriteFile(state+"/projects/"+p.ID+".json", []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("project unreadable: got %s, want pass", out)
	}
	// No reader wired in.
	useWorkers(t, nil)
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("no reader: got %s, want pass", out)
	}
}

func TestWatchGateSlowReadLetsStopThrough(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	old := watchGateTimeout
	watchGateTimeout = 50 * time.Millisecond
	defer func() { watchGateTimeout = old }()
	release := make(chan struct{})
	defer close(release)
	useWorkers(t, func(ctx context.Context, _ string, _ time.Duration) (watch.Snapshot, error) {
		<-release
		return watch.Snapshot{Rows: []watch.Row{working}}, nil
	})
	start := time.Now()
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
}

func TestWatchGateProjectWatchSkipsTheWorkersRead(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, []watch.Row{working})
	registerWatch(t, p)
	useWorkers(t, func(context.Context, string, time.Duration) (watch.Snapshot, error) {
		t.Error("workers read although a project watch runs")
		return watch.Snapshot{}, nil
	})
	fireInput(t, cfg, "watch-gate", gateStop(false))
}

func TestWatchGateNoteAndOff(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	cfg.Rules = map[string]string{"watch-gate": "note"}
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("note: got %s, want no output: any Stop output makes Claude continue", out)
	}
	recs := records(t, "guard")
	if len(recs) != 1 || recs[0].Rule != "watch-gate" || recs[0].Action != "stop-allowed" {
		t.Errorf("guard records %+v, want one watch-gate stop-allowed", recs)
	}
	cfg.Rules = map[string]string{"watch-gate": "off"}
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("off: got %s", out)
	}
}

func TestWatchGateIsACoordinatorRule(t *testing.T) {
	if r, ok := rules["watch-gate"]; !ok || !r.coordinator || r.stateful {
		t.Errorf("rule = %+v, %v", r, ok)
	}
}

func TestWatchGateInvalidSilenceLetsStopThrough(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	zero := int64(0)
	cfg.Watch.SilentMinutes = &zero
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass: qm watch refuses this config too", out)
	}
}

func TestWatchGateInvalidCheckinLetsStopThrough(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	minus := int64(-1)
	cfg.Watch.CheckinMinutes = &minus
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass: qm watch refuses this config too", out)
	}
}

func TestWatchGateInvalidWaitingOrReminderLetsStopThrough(t *testing.T) {
	for name, set := range map[string]func(*config.Config, *int64){
		"waiting_minutes":       func(c *config.Config, v *int64) { c.Watch.WaitingMinutes = v },
		"done_reminder_minutes": func(c *config.Config, v *int64) { c.Watch.DoneReminderMinutes = v },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := setup(t)
			gateProject(t, []watch.Row{working})
			minus := int64(-1)
			set(&cfg, &minus)
			if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
				t.Errorf("got %s, want pass: qm watch refuses this config too", out)
			}
		})
	}
}

// A watch that starts while the workers are read counts: the watches are read
// again after the snapshot.
func TestWatchGateReadsTheWatchesAfterTheSnapshot(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, []watch.Row{working})
	useWorkers(t, func(context.Context, string, time.Duration) (watch.Snapshot, error) {
		registerWatch(t, p)
		return watch.Snapshot{Rows: []watch.Row{working}}, nil
	})
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

// After /clear the session id is another; the process keeps its environment.
func TestWatchGateFollowsTheCoordinatorThroughClear(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	cleared := gateStop(false)
	cleared["session_id"] = "id-after-clear"
	if out := fireInput(t, cfg, "watch-gate", cleared); len(out) != 0 {
		t.Errorf("no name: got %s, want pass", out)
	}
	t.Setenv("QM_SESSION_NAME", "shop-other")
	if out := fireInput(t, cfg, "watch-gate", cleared); len(out) != 0 {
		t.Errorf("another name: got %s, want pass", out)
	}
	t.Setenv("QM_SESSION_NAME", "shop-coord")
	wantBlock(t, fireInput(t, cfg, "watch-gate", cleared), "qm watch")
}

// adoptedGate makes the coordinator a qm up --adopt took over: the project is
// on record, the session has no qm environment, and its folder is the root.
func adoptedGate(t *testing.T, rows []watch.Row) up.Project {
	t.Helper()
	p := gateProject(t, rows)
	t.Setenv("QM_PROJECT_ID", "")
	t.Setenv("QM_SESSION_NAME", "")
	t.Setenv("QM_ROLE", "")
	return p
}

func TestWatchGateAdoptedCoordinator(t *testing.T) {
	cfg := setup(t)
	p := adoptedGate(t, []watch.Row{working, waiting})
	stop := func(session, cwd string) map[string]any {
		in := gateStop(false)
		in["session_id"] = session
		in["cwd"] = cwd
		return in
	}
	for _, c := range []struct {
		name, session, cwd string
		block              bool
	}{
		{"the recorded coordinator", gateCoordinator, p.Root, true},
		{"a worker or hand-opened session of the folder", "other-session", p.Root, false},
		{"no session id", "", p.Root, false},
		{"a folder of no project", gateCoordinator, t.TempDir(), false},
		{"no folder", gateCoordinator, "", false},
	} {
		out := fireInput(t, cfg, "watch-gate", stop(c.session, c.cwd))
		if c.block {
			wantBlock(t, out, "2 workers run")
		} else if len(out) != 0 {
			t.Errorf("%s: got %s, want pass", c.name, out)
		}
	}
}

func TestWatchGateEnvironmentWinsOverTheFolder(t *testing.T) {
	cfg := setup(t)
	gateProject(t, []watch.Row{working}) // QM_PROJECT_ID names it; coordinator gateCoordinator
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other := up.Project{ID: up.ProjectID(root), Root: root, Workspace: "other", Coordinator: up.Session{ID: "other-coord", Name: "other-coord"}}
	if err := up.Save(other); err != nil {
		t.Fatal(err)
	}
	in := gateStop(false)
	in["cwd"] = other.Root // a folder of a second project
	wantBlock(t, fireInput(t, cfg, "watch-gate", in), "qm watch")
	in["session_id"] = "other-coord" // the folder's coordinator is not the environment project's
	if out := fireInput(t, cfg, "watch-gate", in); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateFolderProjectIgnoresTheName(t *testing.T) {
	cfg := setup(t)
	p := adoptedGate(t, []watch.Row{working})
	t.Setenv("QM_SESSION_NAME", "shop-coord") // stale, in a side session
	in := gateStop(false)
	in["session_id"] = "side-session"
	in["cwd"] = p.Root
	if out := fireInput(t, cfg, "watch-gate", in); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateUnreadableProjectFromFolderLogsWhy(t *testing.T) {
	cfg := setup(t)
	p := adoptedGate(t, []watch.Row{working})
	state, _ := paths.StateDir()
	if err := os.WriteFile(state+"/projects/"+p.ID+".json", []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := gateStop(false)
	in["cwd"] = p.Root
	if out := fireInput(t, cfg, "watch-gate", in); len(out) != 0 {
		t.Fatalf("got %s, want pass", out)
	}
	recs, err := declog.Read(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Kind == "error" && r.Rule == "watch-gate" && strings.Contains(r.Detail, "project") {
			return
		}
	}
	t.Errorf("no error logged: %+v", recs)
}

// fileQuestion files an open question of p; blocking marks it so.
func fileQuestion(t *testing.T, p up.Project, title string) qstore.Question {
	t.Helper()
	q, err := qstore.File(p.ID, qstore.Draft{Title: title, Options: []qstore.Option{{Text: "yes"}, {Text: "no"}}, Pick: 1}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestWatchGateBlocksOnOpenQuestionsOnce(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, nil)
	fileQuestion(t, p, "One")
	out := fireInput(t, cfg, "watch-gate", gateStop(false))
	wantBlock(t, out, "1 question is open", "qm watch", "background")
	if strings.Count(decode(t, out).Reason, ".") != 1 {
		t.Errorf("reason %q should be one sentence", decode(t, out).Reason)
	}
	// Once in a row: the next stop goes through.
	if out := fireInput(t, cfg, "watch-gate", gateStop(true)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
	fileQuestion(t, p, "Two")
	wantBlock(t, fireInput(t, cfg, "watch-gate", gateStop(false)), "2 questions are open")
}

func TestWatchGateOpenQuestionsPassWithAProjectWatch(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, nil)
	fileQuestion(t, p, "One")
	registerWatch(t, p)
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateOpenQuestionsNeedAProjectWatch(t *testing.T) {
	// A watch by name covers its worker, never the questions.
	cfg := setup(t)
	p := gateProject(t, []watch.Row{working})
	fileQuestion(t, p, "One")
	registerWatch(t, p, "alpha")
	wantBlock(t, fireInput(t, cfg, "watch-gate", gateStop(false)), "1 question is open")
}

func TestWatchGateWorkersAndQuestionsInOneSentence(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, []watch.Row{working})
	fileQuestion(t, p, "One")
	out := fireInput(t, cfg, "watch-gate", gateStop(false))
	wantBlock(t, out, "1 worker runs", "1 question is open", "qm watch")
	if strings.Count(decode(t, out).Reason, ".") != 1 {
		t.Errorf("reason %q should be one sentence", decode(t, out).Reason)
	}
}

func TestWatchGateClosedQuestionsPass(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, nil)
	a, b := fileQuestion(t, p, "One"), fileQuestion(t, p, "Two")
	if _, err := qstore.AnswerQuestion(p.ID, a.ID, 1, "", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := qstore.Withdraw(p.ID, b.ID, "moot", time.Now()); err != nil {
		t.Fatal(err)
	}
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateUnreadableQuestionsPass(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, nil)
	dir, err := qstore.Dir(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateQuestionsOnlyForTheCoordinator(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, nil)
	fileQuestion(t, p, "One")
	in := gateStop(false)
	in["session_id"] = "someone-else"
	t.Setenv("QM_SESSION_NAME", "")
	if out := fireInput(t, cfg, "watch-gate", in); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateSlowQuestionsLetStopThrough(t *testing.T) {
	// The workers are unwatched, but the question folder takes the rest of the
	// gate's time: the stop goes through, as for a slow workers read.
	cfg := setup(t)
	gateProject(t, []watch.Row{working})
	old, oldList := watchGateTimeout, listQuestions
	watchGateTimeout = 50 * time.Millisecond
	release := make(chan struct{})
	listQuestions = func(string) ([]qstore.Question, []error) { <-release; return nil, nil }
	defer func() { watchGateTimeout, listQuestions = old, oldList; close(release) }()
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}

func TestWatchGateProjectWatchBegunDuringTheQuestionsRead(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, []watch.Row{working})
	fileQuestion(t, p, "One")
	oldList := listQuestions
	defer func() { listQuestions = oldList }()
	listQuestions = func(id string) ([]qstore.Question, []error) {
		registerWatch(t, p)
		return oldList(id)
	}
	if out := fireInput(t, cfg, "watch-gate", gateStop(false)); len(out) != 0 {
		t.Errorf("got %s, want pass", out)
	}
}
