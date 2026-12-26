package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/hooks"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/outcomes"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/transcript"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

const watchUsage = `usage:
  qm watch [--silent DURATION] [--timeout DURATION] [--interval DURATION] [--wait-start DURATION] [--checkin DURATION] [NAME...]

Waits until a worker of this project stops, goes silent, waits too long or
goes away, or one of its questions is answered, prints why and exits 0. Run it in the background: its exit wakes
the coordinator.
A worker that ended its turn while a background task of its own runs, or a
wakeup is scheduled, is waiting: it is never silent, and the watch goes on.
After watch.waiting_minutes (60, 0: no bound) the wait is reported once, as
"NAME waited N min on its own task" (state long-wait); look at the worker's
tab, the task may hang.
With names it watches those workers, else every unfinished worker. Each stop,
silence, long wait and disappearance is reported once: a worker already
stopped, silent, long-waiting or gone at the start is reported at once, unless
an earlier watch reported it, and then it is listed as (reported); only a
silent or long-wait one is waited for, since it can still stop. A watch prints
and exits only for the events it reported itself.
When no event comes for the check-in time while a worker works, waits
(long-wait too) or is silent and reported, it prints a check-in instead (one
line per unfinished worker: state, age, time since its last write, context,
its last tool call) and exits 0. A check-in is no event and marks nothing; read
it, then start the watch again.
Without names it also waits for the project's open questions (qm ask): an
open question counts like a working worker. When one is answered in the store
(qm answer) it prints the answer and exits 0: the question's id and
title, the chosen option's number and text, the note, what it blocked and its
issue; the notifier gets the id alone. Each answer is reported once, the same
way as a stop; one given while no watch ran is reported by the next watch. A
withdrawn question is no event; when it was the last thing to wait for, the
watch ends with "no worker or open question left to wait for".
With open questions and no unfinished worker the watch says it waits for
their answers and has no check-in (a check-in is about workers); with
workers, the start and a check-in add one line that counts the open questions
and names the blocking ones. A watch with names waits for no question.
A task problem a session of the project recorded (qm problem) or a reviewer
reported (a review's problems) is an event too: "NAME reported a problem:
TEXT" ("review ID on branch BRANCH reported a problem: TEXT" for a reviewer's),
and the notifier gets the line without the text. Each problem is reported
once, the same way as an answer; a watch with names reports only its workers'.
A reviewer's environment problem is no event: qm spawn review counts it with
the review's result.
A worker that stopped, was reported and has stayed stopped for longer than
watch.done_reminder_minutes (30, 0: none) without being marked done is named
in one more line, with the command that closes it (qm up done NAME; qm finish
NAME once its pull request is merged), with an event, in a check-in, and when
the watch ends with "no worker left to wait for". It is no event: it wakes
nobody and marks nothing; run the command when the worker's work is accepted,
else leave the worker.
Each way the watch ends writes one line on stderr: "qm watch: ended:" and
why (an event was reported, check-in, nothing left to wait for, timeout),
or the signal that ended it (SIGINT, SIGTERM, SIGHUP, SIGUSR1, SIGUSR2) and
its exit code, 128 plus the signal's number; an error is a line of its own.
Claude Code reports a background command whose shell a SIGTERM ended as exit
code 144: a pkill -f "qm watch" ends every project's watch that way. Stop a
watch with the tool that started it.

  --silent DURATION    silence threshold (default: watch.silent_minutes, 10m)
  --timeout DURATION   give up after this long, exit 0 (default: none)
  --interval DURATION  time between checks (default 15s)
  --wait-start DURATION  with names: how long a worker already reported
                       stopped is waited for to work again (default 2m, 0: not
                       waited for); --timeout still caps it
  --checkin DURATION   check in after this long without an event (default:
                       watch.checkin_minutes, 15m, 0: no check-in); --timeout
                       still caps it
`

// watchNow and watchSleep are qm watch's clock; tests replace them.
var (
	watchNow   = time.Now
	watchSleep = watch.Sleep
)

// errNoProject: the working folder is in no qm up project.
var errNoProject = errors.New("no project here")

func init() {
	commands["watch"] = command{"wait until a worker of this project stops or a question is answered: qm watch [NAME...]", runWatch}
}

// runWatch runs qm watch. Exit 0 on an event, a timeout or nothing to wait
// for; 2 on bad input or outside a project; 1 on another failure; 128 plus
// the signal's number when interrupted.
func runWatch(args []string, stdout, stderr io.Writer) int {
	if isHelp(args) {
		_, _ = fmt.Fprint(stdout, watchUsage)
		return 0
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, watchSignals()...)
	defer signal.Stop(sigs)
	got := make(chan syscall.Signal, 1)
	go func() {
		select {
		case s := <-sigs:
			if n, ok := s.(syscall.Signal); ok {
				got <- n
			}
			cancel()
		case <-ctx.Done():
		}
	}()
	why, err := watchRun(ctx, args, stdout, stderr)
	sig := 0
	select {
	case s := <-got:
		sig = int(s)
	default:
	}
	return watchExitWhy(why, err, sig, stderr)
}

// watchSignals are the signals that end qm watch, each named on its way
// out: an interrupt and a kill always, a closed terminal and the user
// signals unless they are ignored (nohup), which they stay.
func watchSignals() []os.Signal {
	sigs := []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	for _, s := range []os.Signal{syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGUSR2} {
		if !signal.Ignored(s) {
			sigs = append(sigs, s)
		}
	}
	return sigs
}

// watchExit is qm watch's exit code for err; sig is the signal that
// interrupted it (0 for none). An interrupt never exits 0.
func watchExit(err error, sig int, stderr io.Writer) int {
	return watchExitWhy("", err, sig, stderr)
}

// watchExitWhy is watchExit that also writes why the watch ended, one
// line on stderr for every way it ends: why (watch.Why*) on success, the
// signal by name on an interrupt, the error otherwise.
func watchExitWhy(why string, err error, sig int, stderr io.Writer) int {
	switch {
	case err == nil && sig == 0:
		if why == "" {
			why = "done"
		}
		printLine(stderr, "qm watch: ended: %s", why)
		return 0
	case err == nil, errors.Is(err, context.Canceled):
		if sig == 0 {
			sig = int(syscall.SIGINT)
		}
		printLine(stderr, "qm watch: ended: %s (exit %d)", signalName(syscall.Signal(sig)), 128+sig)
		return 128 + sig
	case errors.Is(err, errUsage), errors.Is(err, watch.ErrUnknownName), errors.Is(err, up.ErrInput), errors.Is(err, errNoProject):
		printErr(stderr, "qm watch", err)
		if !errors.Is(err, errNoProject) {
			_, _ = fmt.Fprint(stderr, watchUsage)
		}
		return 2
	default:
		printErr(stderr, "qm watch", err)
		return 1
	}
}

// signalName is a signal's name, SIGTERM for one; its number when it has
// none known here.
func signalName(s syscall.Signal) string {
	switch s {
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGUSR1:
		return "SIGUSR1"
	case syscall.SIGUSR2:
		return "SIGUSR2"
	}
	return fmt.Sprintf("signal %d", int(s))
}

type watchFlags struct {
	silent, timeout, interval, waitStart, checkin time.Duration
	// doneReminder is watch.done_reminder_minutes: a setting of the config only.
	doneReminder time.Duration
	// waiting is watch.waiting_minutes, also a setting of the config only.
	waiting time.Duration
	names   []string
}

// parseWatch reads flags and names in any order.
func parseWatch(args []string, cfg config.Config) (watchFlags, error) {
	silent, err := cfg.SilentThreshold()
	if err != nil {
		return watchFlags{}, err
	}
	checkin, err := cfg.CheckinInterval()
	if err != nil {
		return watchFlags{}, err
	}
	// Every watch.* setting must be right, the long-wait bound too (readWorkers
	// reads it): qm watch does not start with a wrong one.
	if err := cfg.ValidateWatch(); err != nil {
		return watchFlags{}, err
	}
	reminder, err := cfg.DoneReminder()
	if err != nil {
		return watchFlags{}, err
	}
	waiting, err := cfg.WaitingThreshold()
	if err != nil {
		return watchFlags{}, err
	}
	f := watchFlags{waiting: waiting, silent: silent, interval: 15 * time.Second, waitStart: 2 * time.Minute, checkin: checkin, doneReminder: reminder}
	fl := flag.NewFlagSet("watch", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	fl.DurationVar(&f.silent, "silent", f.silent, "")
	fl.DurationVar(&f.timeout, "timeout", 0, "")
	fl.DurationVar(&f.interval, "interval", f.interval, "")
	fl.DurationVar(&f.waitStart, "wait-start", f.waitStart, "")
	fl.DurationVar(&f.checkin, "checkin", f.checkin, "")
	for {
		if err := fl.Parse(args); err != nil {
			return watchFlags{}, fmt.Errorf("%w: %v", errUsage, err)
		}
		args = fl.Args()
		if len(args) == 0 {
			break
		}
		f.names = append(f.names, args[0])
		args = args[1:]
	}
	switch {
	case f.silent <= 0:
		return watchFlags{}, fmt.Errorf("%w: --silent must be positive", errUsage)
	case f.interval <= 0:
		return watchFlags{}, fmt.Errorf("%w: --interval must be positive", errUsage)
	case f.waitStart < 0:
		return watchFlags{}, fmt.Errorf("%w: --wait-start must not be negative", errUsage)
	case f.timeout < 0:
		return watchFlags{}, fmt.Errorf("%w: --timeout must not be negative", errUsage)
	case f.checkin < 0:
		return watchFlags{}, fmt.Errorf("%w: --checkin must not be negative", errUsage)
	}
	return f, nil
}

func watchMain(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	_, err := watchRun(ctx, args, stdout, stderr)
	return err
}

// watchRun is qm watch's work; why says why it ended when err is nil
// (watch.Why*).
func watchRun(ctx context.Context, args []string, stdout, stderr io.Writer) (why string, err error) {
	start := watchNow() // --timeout counts from here: one deadline for the whole watch
	cfg, err := config.Load()
	if err != nil {
		return "", err
	}
	f, err := parseWatch(args, cfg)
	if err != nil {
		return "", err
	}
	p, ok, err := projectHereBounded(ctx, f.timeout)
	switch {
	case errors.Is(err, errWatchTimeout):
		_, _ = fmt.Fprintf(stdout, "qm watch: timeout after %v; no change\n", f.timeout)
		return watch.WhyTimeout, nil
	case err != nil:
		return "", err
	case !ok:
		return "", errNoProject
	}
	defer recordWatch(stderr, p.ID, f.names)()
	home, _ := os.UserHomeDir()
	tints, err := cfg.Tints()
	if err != nil {
		printLine(stderr, "qm watch: note: %s", tintNotes("", err)[0])
	}
	var readQuestions func(context.Context) ([]questions.Question, error)
	if len(f.names) == 0 {
		readQuestions = (&questionReader{project: p.ID, up: &p}).read
	}
	return watch.RunWhy(ctx, watch.Options{Names: f.names, Prefixes: up.Prefixes(cfg, p), Timeout: f.timeout, Start: start, Interval: f.interval, WaitStart: f.waitStart, Checkin: f.checkin, DoneReminder: f.doneReminder, WorkersQuiet: cfg.WorkerQuiet()}, watch.Deps{
		Snapshot: func(ctx context.Context) (watch.Snapshot, error) {
			return workersSnapshotWith(ctx, p.ID, f.silent, f.waiting)
		},
		Now:   watchNow,
		Sleep: watchSleep,
		Marks: fileMarks{path: marksPath(p.ID)},
		Notify: func(ctx context.Context, text string) error {
			return hooks.NotifyContext(ctx, cfg, "qm watch", text)
		},
		Doing:     watchDoing,
		Questions: readQuestions,
		Answers:   fileMarks{path: answerMarksPath(p.ID)},
		Told: func(context.Context) (questions.ToldMarks, error) {
			return questions.Told(p.ID)
		},
		Waiter: func(name string) bool { return questions.WaiterRuns(p.ID, name) },
		ClaimTold: func(ctx context.Context, key string, stamp int64) (bool, string, error) {
			claimed, holder, kept, err := questions.ClaimToldReport(ctx, p.ID, key, stamp, questions.ByWatch)
			toldResetNote(stderr, "qm watch", kept)
			return claimed, holder, err
		},
		Tint:  watchTints(p.ID, tints, start),
		Tints: fileMarks{path: tintMarksPath(p.ID)},
		Panel: keepDock,
		List: func(ctx context.Context) error {
			_, err := listProject(ctx, pageCtl(), p.ID)
			if errors.Is(err, errUnlisted) {
				return watch.ErrNotNow
			}
			return err
		},
		Seen: watchSeen,
		Home: home,
		Out:  stdout,
		Err:  stderr,
	})
}

// errWatchTimeout: the project lookup used up --timeout.
var errWatchTimeout = errors.New("watch timeout")

// projectHereBounded is projectHere, given up on when ctx ends (its error) or
// timeout (0: none) passes (errWatchTimeout): the lookup counts against the
// watch's one deadline.
func projectHereBounded(ctx context.Context, timeout time.Duration) (up.Project, bool, error) {
	type result struct {
		p   up.Project
		ok  bool
		err error
	}
	done := make(chan result, 1)
	go func() {
		p, ok, err := projectHere()
		done <- result{p, ok, err}
	}()
	var expired <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		expired = t.C
	}
	select {
	case r := <-done:
		return r.p, r.ok, r.err
	case <-ctx.Done():
		return up.Project{}, false, ctx.Err()
	case <-expired:
		return up.Project{}, false, errWatchTimeout
	}
}

// projectHere is the qm up project the working folder belongs to, found the
// way qm up done finds it: QM_PROJECT_ID, else the folder's project (from a
// linked worktree, the main worktree's).
func projectHere() (up.Project, bool, error) {
	if id := os.Getenv("QM_PROJECT_ID"); id != "" {
		return up.LoadID(id)
	}
	wd, err := upWorkDir()
	if err != nil {
		return up.Project{}, false, err
	}
	return up.ProjectFor(wd)
}

// workersSnapshot is the watch gate's reading of the project's workers
// (hooks.ProjectWorkers, whose signature has no waiting bound): the long-wait
// bound is read from the config.
func workersSnapshot(ctx context.Context, id string, silent time.Duration) (watch.Snapshot, error) {
	cfg, err := config.Load()
	if err != nil {
		return watch.Snapshot{}, err
	}
	waiting, err := cfg.WaitingThreshold()
	if err != nil {
		return watch.Snapshot{}, err
	}
	return workersSnapshotWith(ctx, id, silent, waiting)
}

// workersSnapshotWith reads the project's workers and their states now, or
// gives up when ctx ends. The project is read again each time, so a worker
// marked done or replaced since leaves. A watch fixes both thresholds when it
// starts, as it does its other settings.
func workersSnapshotWith(ctx context.Context, id string, silent, waiting time.Duration) (watch.Snapshot, error) {
	type result struct {
		s   watch.Snapshot
		err error
	}
	done := make(chan result, 1)
	go func() {
		s, err := readWorkers(id, silent, waiting)
		done <- result{s, err}
	}()
	select {
	case r := <-done:
		return r.s, r.err
	case <-ctx.Done():
		return watch.Snapshot{}, ctx.Err()
	}
}

// readWorkers is workersSnapshotWith's work. The process list is read only
// when the project has a worker to show; a failed one makes every state
// unknown, with the reason as the snapshot's note.
func readWorkers(id string, silent, waiting time.Duration) (watch.Snapshot, error) {
	p, ok, err := up.LoadID(id)
	if err != nil {
		return watch.Snapshot{}, err
	}
	if !ok {
		return watch.Snapshot{}, errNoProject
	}
	return readWorkersOf(p, silent, waiting)
}

// readWorkersOf is readWorkers for project p as it is given.
func readWorkersOf(p up.Project, silent, waiting time.Duration) (watch.Snapshot, error) {
	// With the workers a qm spawn worker that stopped left reserved: they may
	// run. One still being started is shown once it is logged.
	starting, err := spawn.ListStarting()
	if err != nil {
		return watch.Snapshot{}, err
	}
	recs, err := declog.Read(time.Time{})
	if err != nil {
		return watch.Snapshot{}, err
	}
	recs = addStopped(recs, starting)
	handoff, err := up.HandoffDir()
	if err != nil {
		return watch.Snapshot{}, err
	}
	problems := watch.Problems(p, recs)
	cands, err := watch.Workers(p, recs, handoff)
	if err != nil {
		return watch.Snapshot{}, err
	}
	if len(cands) == 0 {
		return watch.Snapshot{Problems: problems}, nil
	}
	m, err := readMachine(context.Background(), silent, waiting)
	if err != nil {
		return watch.Snapshot{}, err
	}
	s := watch.Snapshot{Rows: workerRows(p, recs, cands, m), Problems: problems}
	if m.Detect != nil {
		s.Note = m.Detect.Error()
	}
	return s, nil
}

// addStopped is recs with the reserved Records of starting whose qm stopped.
func addStopped(recs []route.Record, starting []spawn.Starting) []route.Record {
	return spawn.AddStarting(recs, slices.DeleteFunc(starting, func(s spawn.Starting) bool { return s.Running }))
}

// workerRows are the rows of p's workers cands on m, each with its tab.
func workerRows(p up.Project, recs []route.Record, cands []up.Candidate, m watch.Machine) []watch.Row {
	m.Reserved = append([]string{p.Coordinator.ID}, p.PastCoordinators...)
	rows := watch.Rows(p.Root, cands, m)
	tabs := watch.Tabs(p, recs, cands)
	for i := range rows {
		rows[i].Tab = tabs[rows[i].SessionID]
	}
	return rows
}

// readMachine reads the running sessions; a process list that failed is its
// Detect.
func readMachine(ctx context.Context, silent, waiting time.Duration) (watch.Machine, error) {
	claudeDir, err := paths.ClaudeDir()
	if err != nil {
		return watch.Machine{}, err
	}
	cc, err := outcomes.DefaultClaude()
	if err != nil {
		return watch.Machine{}, err
	}
	m := watch.Machine{
		Now:     watchNow(),
		Silent:  silent,
		Waiting: waiting,
		Starts:  map[int]time.Time{},
		Turn:    hookTurn,
		Transcript: func(sid string) string {
			path, _ := cc.TranscriptPath(sid)
			return path
		},
		Activity: watch.Activity,
		Context: func(path string) int {
			last, _ := transcript.LastContext(path)
			return last.Context
		},
	}
	procs, err := upProcsCtx(ctx)
	if err == nil {
		m.Live, err = claudecode.LiveCtx(ctx, claudeDir, procs)
		m.Files = watch.PIDFileSessions(claudeDir, m.Live)
	}
	m.Detect = err
	for _, pr := range procs {
		if t, ok := claudecode.ProcStart(pr); ok {
			m.Starts[pr.PID] = t
		}
	}
	return m, nil
}

// hookTurn is a session's turn as its turn hooks stored it; unknown when
// none ran or it cannot be read.
func hookTurn(sessionID string) watch.Turn {
	t, err := hooks.ReadTurn(sessionID)
	if err != nil || !t.Known {
		return watch.Turn{}
	}
	return watch.Turn{Known: true, Open: t.Open, At: t.At, PID: t.PID, Pending: t.Tasks > 0 || t.Crons > 0}
}

// marksPath is where qm watch keeps a project's marks:
// <state>/watch/<project id>.json; "" when the state folder is unknown.
func marksPath(id string) string {
	dir, err := paths.StateDir()
	if err != nil || id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return ""
	}
	return filepath.Join(dir, "watch", id+".json")
}

// tintMarksPath is where qm watch keeps what it tinted, beside the marks of the
// events and under a lock of its own: a tint may take seconds, and must not
// hold up another watch's report.
func tintMarksPath(id string) string {
	p := marksPath(id)
	if p == "" {
		return ""
	}
	return strings.TrimSuffix(p, ".json") + ".tints.json"
}

// fileMarks keeps the marks in one JSON file. Update takes an exclusive
// flock on <file>.lock (giving up when ctx ends) and holds it while it reads, changes and rewrites the file
// (through a temporary file and a rename), so overlapping watches merge
// their marks instead of replacing each other's.
type fileMarks struct{ path string }

func (f fileMarks) Load() (watch.Marks, error) {
	if f.path == "" {
		return watch.Marks{}, errors.New("no state folder")
	}
	return readMarks(f.path)
}

func readMarks(path string) (watch.Marks, error) {
	m := watch.Marks{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return watch.Marks{}, fmt.Errorf("%s: %w", path, err)
	}
	if m == nil { // the file holds JSON null
		m = watch.Marks{}
	}
	return m, nil
}

func (f fileMarks) Update(ctx context.Context, fn func(watch.Marks) bool) (err error) {
	if f.path == "" {
		return errors.New("no state folder")
	}
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(f.path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := lock.Close(); err == nil {
			err = cerr
		}
	}()
	if err := flockCtx(ctx, lock); err != nil {
		return fmt.Errorf("lock %s: %w", lock.Name(), err)
	}
	m, err := readMarks(f.path)
	if err != nil {
		m = watch.Marks{} // a broken file is rewritten whole
	}
	if !fn(m) {
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".marks-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), f.path)
}

// flockCtx takes an exclusive flock on f, trying again every few
// milliseconds until ctx ends (then with ctx's error).
func flockCtx(ctx context.Context, f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// watchDoing is the last tool call of a worker's session, from its
// transcript's tail: its name and a short target; "" for both when the
// transcript is missing or holds none.
func watchDoing(r watch.Row) (tool, target string) {
	cc, err := outcomes.DefaultClaude()
	if err != nil {
		return "", ""
	}
	path, _ := cc.TranscriptPath(r.Current)
	if path == "" {
		return "", ""
	}
	t, err := transcript.LastTool(path)
	if err != nil {
		return "", ""
	}
	return t.Name, t.Target
}

// watchSeen clears the unseen count of the tabs of rows, quiet workers', in
// agterm: only a tab that still runs the worker (its foreground is the
// worker's claude) and is not split into panes, whose count is the whole
// tab's. agterm's tabs are read once; a failure clears nothing, or leaves the
// rest, until ctx ends.
func watchSeen(ctx context.Context, rows []watch.Row) {
	tabs, err := upAgtermCtl.Tabs(ctx)
	if err != nil {
		return
	}
	byID := map[string]launch.SessionRef{}
	for _, t := range tabs {
		byID[t.ID] = t
	}
	for _, r := range rows {
		t, ok := byID[r.Tab.ID]
		if !ok || t.Split || ctx.Err() != nil {
			continue
		}
		if _, claude := claudecode.ClaudeArgs(t.Foreground); !claude || up.RunsOther(t, []string{r.SessionID, r.Current}, r.Cwd, true) {
			continue
		}
		_ = upAgtermCtl.Seen(ctx, r.Tab.ID)
	}
}
