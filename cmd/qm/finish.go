package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

const finishUsage = `usage:
  qm finish [--dry-run] NAME
`

func init() {
	commands["finish"] = command{"clean up a worker whose pull request is merged: qm finish [--dry-run] NAME", runFinish}
}

// qm finish runs git and gh, lists the processes' folders, closes terminal
// sessions and marks the worker done through these; tests replace them.
var (
	finishRun   up.DirRunner                                = up.ExecDir
	finishProcs func(context.Context) ([]up.ProcCwd, error) = up.ProcCwds
	finishSleep func(time.Duration)                         = time.Sleep
	finishTerms up.Terminals                                = refTerms{}
	finishLive  func() (map[string]bool, error)             = finishLiveSessions
	finishMark                                              = markDone
)

// finishStepTimeout bounds the proof, and each step after it.
const finishStepTimeout = 2 * time.Minute

// runFinish runs qm finish. Exit 0 when every step ran (a step that left
// something, and said why, ran too); 1 without the proof, or when a step
// failed; 2 on bad input, or outside a recorded project.
func runFinish(args []string, stdout, stderr io.Writer) int {
	defer stopOnSilentTmux("qm finish", stderr)()
	err := finishMain(args, stdout, stderr)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage), errors.Is(err, up.ErrInput):
		printErr(stderr, "qm finish", err)
		_, _ = fmt.Fprint(stderr, finishUsage)
		return 2
	case errors.Is(err, errQuiet):
		return 1
	default:
		printErr(stderr, "qm finish", err)
		return 1
	}
}

// finishProject is the project qm finish acts in: QM_PROJECT_ID's, else that
// of the current folder. where says which of the two named it: the variable's
// name, or the folder.
func finishProject() (p up.Project, where string, err error) {
	id, where := os.Getenv("QM_PROJECT_ID"), "QM_PROJECT_ID"
	if id == "" {
		wd, err := upWorkDir()
		if err != nil {
			return p, wd, err
		}
		found, ok, err := up.ProjectFor(wd)
		if err != nil {
			return p, wd, err
		}
		if !ok {
			return p, wd, fmt.Errorf("%w: no qm up project here (%s)", up.ErrInput, wd)
		}
		id, where = found.ID, wd
	}
	p, found, err := up.LoadID(id)
	if err == nil && !found {
		err = fmt.Errorf("%w: no qm up project here (%s)", up.ErrInput, where)
	}
	return p, where, err
}

// finishPick is the worker qm finish input takes of cands, the sessions of
// project p, with its full name. of are cands without the sessions of the name
// that never ran, and never those of them that end with it (doneOf). starting
// are the workers being started, listed before cands were read.
func finishPick(stderr io.Writer, p up.Project, cands []up.Candidate, starting []spawn.Starting, input string) (name string, c up.Candidate, of, never []up.Candidate, err error) {
	if name, err = resolveWorkerName(stderr, "qm finish", p, cands, input); err != nil {
		return name, c, nil, nil, err
	}
	if of, never, err = doneOf(name, cands, starting); err != nil {
		return name, c, nil, nil, err
	}
	c, ok := up.NewestWorker(of, name)
	if !ok {
		err = fmt.Errorf("%w: no worker %q in project %s", up.ErrInput, name, p.ID)
	}
	return name, c, of, never, err
}

// finishMain runs qm finish NAME: once the worker's pull request is proven
// merged at its branch's tip (up.ProveMerged), it marks the worker done and
// closes its terminal session, removes its worktree, deletes its local and
// remote branch, and fast-forwards the main checkout, each only on its own
// proof. The project is found as qm up done finds it.
func finishMain(args []string, stdout, stderr io.Writer) error {
	var dry bool
	fs := flag.NewFlagSet("qm finish", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&dry, "dry-run", false, "print each step and its proof; change nothing")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if fs.NArg() != 1 || strings.HasPrefix(fs.Arg(0), "-") {
		return fmt.Errorf("%w: qm finish takes one worker name", errUsage)
	}
	p, where, err := finishProject()
	if err != nil {
		return err
	}
	_, err = finishOne(stdout, stderr, p, where, fs.Arg(0), dry, false, "")
	if no := (*unchanged)(nil); errors.As(err, &no) {
		printLine(stderr, "qm finish %s: nothing changed: %s", no.name, no.why)
		return errQuiet
	}
	return err
}

// otherSession is why nothing was done for a name: its newest worker is not the
// session that was expected.
type otherSession string

func (o otherSession) Error() string { return string(o) }

// unchanged is why finishOne changed nothing for worker name.
type unchanged struct {
	name string
	why  error
}

func (u *unchanged) Error() string { return u.why.Error() }
func (u *unchanged) Unwrap() error { return u.why }

// finishOne is qm finish for the worker of project p that input names, and for
// qm clean each worker it takes. where says what named the project. With
// mustBeDone, qm clean's, nothing is changed when the newest worker of the name
// is not session want (otherSession), or a session it would mark is not
// marked done already (markDone). removed is the worktree that went, or
// with dry would, also when a later step failed; "" for none. The error is
// errQuiet when a step failed, which is said already; with any other nothing
// was changed.
func finishOne(stdout, stderr io.Writer, p up.Project, where, input string, dry, mustBeDone bool, want string) (removed string, err error) {
	id := p.ID
	// Listed before the sessions are read, as markDone does: a spawn of the
	// name that was starting meanwhile is then seen.
	starting, err := spawn.ListStarting()
	if err != nil {
		return "", err
	}
	recs, err := readUpRecords(stdout)
	if err != nil {
		return "", err
	}
	cands, allLive, err := doneCandidates(p, recs)
	if err != nil {
		return "", err
	}
	name, c, cands, attempts, err := finishPick(stderr, p, cands, starting, input)
	if err != nil {
		return "", err
	}
	if mustBeDone && (want == "" || c.SessionID != want) {
		return "", &unchanged{name, otherSession("the newest worker " + name + " is another session now")}
	}
	ctx, cancel := context.WithTimeout(context.Background(), finishStepTimeout)
	pr, err := up.ProveMerged(ctx, finishRun, c, p.Root)
	cancel()
	if err != nil {
		return "", &unchanged{name, err}
	}
	printLine(stdout, "proof: %s", pr)
	failed, closed, marked := false, false, true
	// The sessions marked done, and why their scratchpads stay.
	var sessions []string
	keep := ""
	if dry {
		// Marked in a copy, which is never saved, as the real run would.
		would := p
		would.Done = maps.Clone(p.Done)
		if _, _, sessions, err = markIn(&would, cands, attempts, allLive, name); err != nil {
			return "", err
		}
		if err := markedBefore(p.Done, sessions); mustBeDone && err != nil {
			return "", &unchanged{name, err}
		}
		more := !allLive && len(attempts) > 0
		keep = finishWouldClose(stdout, name, sessions, up.RecordedTabs(would, recs), more)
	} else {
		closed, failed, sessions, keep, err = finishWorker(stdout, stderr, id, where, name, c, mustBeDone)
		switch {
		case errors.Is(err, errNotDone), mustBeDone && errors.As(err, new(otherSession)):
			return "", &unchanged{name, err}
		case err != nil:
			printErr(stderr, "qm finish: worker "+name+" not marked done", err)
			marked, failed = false, true
		default:
			keepDock()
			printNotes(stdout, listNote(id))
		}
	}
	fin := up.Finisher{Run: finishRun, Procs: finishProcs, Sleep: finishSleep, DryRun: dry}
	step := func(do func(context.Context) up.StepResult) {
		ctx, cancel := context.WithTimeout(context.Background(), finishStepTimeout)
		defer cancel()
		res := do(ctx)
		printLine(stdout, "%s", res.Line)
		failed = failed || res.Failed
	}
	if marked {
		step(func(ctx context.Context) up.StepResult {
			var res up.StepResult
			res, removed = fin.RemoveWorktree(ctx, pr, pr.Folder, closed)
			return res
		})
		step(func(ctx context.Context) up.StepResult { return fin.DeleteBranch(ctx, pr, removed) })
		step(func(ctx context.Context) up.StepResult { return fin.DeleteRemoteBranch(ctx, pr) })
		emptyScratch(stdout, name, sessions, keep, closed, dry)
	} else {
		// Another session of the name may use them by now.
		printLine(stdout, "worker %s: its worktree and branches are left: it was not marked done", name)
	}
	step(func(ctx context.Context) up.StepResult { return fin.FastForwardMain(ctx, pr) })
	if failed {
		return removed, errQuiet
	}
	return removed, nil
}

// finishWouldClose prints, for a dry run, what finishWorker would do with the
// sessions it would mark, and returns why the scratchpads would stay. more
// says the real run may mark sessions the dry run cannot know.
func finishWouldClose(stdout io.Writer, name string, sessions []string, tabs map[string]launch.SessionRef, more bool) (keep string) {
	var refs []string
	for _, sid := range sessions {
		if ref, ok := tabs[sid]; ok && ref.ID != "" {
			refs = append(refs, ref.Launcher+" "+ref.ID)
		}
	}
	what, keep := "it has no terminal session recorded", noTab
	if len(refs) > 0 {
		keep = ""
		what = "would close its " + strings.Join(refs, ", ") + " when it still runs the worker or an idle shell"
	}
	if more {
		what += "; not every running session was read, so it may mark more sessions of the name done"
	}
	printLine(stdout, "worker %s: would mark done (qm up done); %s", name, what)
	return keep
}

// finishWorker marks worker name done, takes qm's tint off its tabs and
// closes them (up.CloseFinished) under the project's lock. closed says
// whether it closed one; failed whether a part of that failed (said on
// stderr). sessions are the ones it marked, and keep why their scratchpads
// stay: "" when their tabs are closed or gone. The error is why it marked none
// and closed nothing; mustBeDone is markDone's.
func finishWorker(stdout, stderr io.Writer, id, where, name string, c up.Candidate, mustBeDone bool) (closed, failed bool, sessions []string, keep string, err error) {
	sid, _, sessions, tabs, err := finishMark(id, where, name, c.SessionID, mustBeDone, stdout, stderr)
	if err != nil {
		return false, false, nil, "", err
	}
	printNotes(stdout, clearTabs(slices.Collect(maps.Values(tabs))...))
	printLine(stdout, "worker %s: marked done (%s): qm up will not restore it", name, sid)
	if len(tabs) == 0 {
		printLine(stdout, "worker %s: no terminal session recorded", name)
		return false, false, sessions, noTab, nil
	}
	closed, gone, failed := closeWorkerTabs(stdout, stderr, id, name, c, tabs, nil)
	if !gone {
		keep = tabLeft
	}
	return closed, failed, sessions, keep, nil
}

// closeWorkerTabs closes worker name's terminal sessions tabs (by session id;
// c is the worker, for its folder) with up.CloseFinished under the project's
// lock, and says what it closed or left, and why. A session in idleOnly is
// closed only in an idle shell, running or not. tabs were read under an
// earlier hold of the lock: a session whose tab the project no longer holds
// now (dropped or replaced meanwhile, by a qm down or a qm up) is left
// alone. closed says whether it closed one; gone that it closed or found
// gone at least one and left none; failed whether a part of it failed (said
// on stderr). It is for a worker already marked done, which stays marked
// whatever fails here.
func closeWorkerTabs(stdout, stderr io.Writer, id, name string, c up.Candidate, tabs map[string]launch.SessionRef, idleOnly map[string]bool) (closed, gone, failed bool) {
	// A session not seen running is closed only in an idle shell, which
	// is safe whether or not it runs elsewhere.
	live, _ := finishLive()
	unlock, err := up.Lock(id)
	if err != nil {
		printErr(stderr, "qm: worker "+name+"'s terminal session not closed", err)
		return false, false, true
	}
	defer unlock()
	p, found, err := up.LoadID(id)
	if err != nil || !found {
		printErr(stderr, "qm: worker "+name+"'s terminal session not closed", errors.Join(err, errors.New("the project was not read")))
		return false, false, true
	}
	recs, err := readUpRecords(io.Discard)
	if err != nil {
		printErr(stderr, "qm: worker "+name+"'s terminal session not closed: the decision log was not read", err)
		return false, false, true
	}
	held := up.RecordedTabs(p, recs)
	ctx, cancel := context.WithTimeout(context.Background(), finishStepTimeout)
	defer cancel()
	ended, open := 0, 0
	for _, s := range slices.Sorted(maps.Keys(tabs)) {
		ref := tabs[s]
		if ref.ID == "" {
			continue
		}
		if h, ok := held[s]; !ok || !up.SameTerminal(ref, h) {
			printLine(stdout, "worker %s: its %s %s is left alone: the project no longer holds it for this worker", name, ref.Launcher, ref.ID)
			open++
			continue
		}
		ref = held[s] // as the project records it now
		step := up.Step{Candidate: c, Action: up.Skip}
		step.SessionID = s
		// A running session is closed in the tab that runs it.
		if live[s] && !idleOnly[s] {
			step.Action = up.Leave
		}
		got, err := up.CloseFinished(ctx, &p, step, ref, finishTerms)
		switch {
		case err != nil:
			printErr(stderr, "qm: worker "+name, err)
			failed = true
			open++
		case up.IsLeftOpen(got.Warning):
			printLine(stdout, "worker %s: its %s %s %s", name, ref.Launcher, ref.ID, got.Warning)
			open++
		case got.ID != "":
			printLine(stdout, "worker %s: closed %s %s", name, got.Launcher, got.ID)
			closed = true
			ended++
		default:
			printLine(stdout, "worker %s: its %s %s is gone already", name, ref.Launcher, ref.ID)
			ended++
		}
	}
	if err := up.Save(p); err != nil {
		printErr(stderr, "qm: the project was not saved", err)
		failed = true
	}
	return closed, ended > 0 && open == 0, failed
}

// finishLiveSessions are the Claude sessions running now.
func finishLiveSessions() (map[string]bool, error) {
	live, err := upLive()
	out := map[string]bool{}
	for sid := range live {
		out[sid] = true
	}
	return out, err
}
