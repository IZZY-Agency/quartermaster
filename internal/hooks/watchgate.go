package hooks

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/paths"
	qstore "github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// ProjectWorkers reads a project's workers and their states the way qm watch
// does (silent is the silence threshold). The qm command sets it: the reading
// lives with qm watch, not here, so the gate and the watch cannot disagree.
// Nil means the gate has no reading and lets every stop through.
var ProjectWorkers func(ctx context.Context, projectID string, silent time.Duration) (watch.Snapshot, error)

// watchGateTimeout bounds the gate's reading of the workers, well under the
// hook's own timeout: past it the stop goes through.
var watchGateTimeout = 6 * time.Second

// watchGate stops the project's coordinator from ending its turn while workers
// it would wait for run and no qm watch covers them, or while questions of the
// project are open and no watch of the whole project runs (a watch by name
// waits for no answer). It refuses a stop once
// in a row (stop_hook_active lets the next one through). Anything it cannot
// read lets the stop through: a broken gate must never trap the coordinator.
func watchGate(c *call) (result, error) {
	if c.in.HookEventName != "Stop" || c.in.StopHookActive || c.in.AgentID != "" || ProjectWorkers == nil {
		return result{}, nil
	}
	p, ok, err := coordinatedProject(c.in)
	if !ok {
		return result{}, err // an error is logged and lets the stop through
	}
	state, err := paths.StateDir()
	if err != nil {
		return result{}, err
	}
	running, err := watch.ActiveWatches(state, p.ID)
	if err != nil {
		return result{}, err
	}
	for _, r := range running {
		if len(r.Names) == 0 {
			return result{}, nil // a watch of the whole project runs
		}
	}
	if err := c.cfg.ValidateWatch(); err != nil {
		// qm watch refuses this config too (any watch.* setting): running it
		// would not satisfy the gate.
		return result{}, nil
	}
	silent, _ := c.cfg.SilentThreshold() // valid: ValidateWatch passed
	ctx, cancel := context.WithTimeout(context.Background(), watchGateTimeout)
	defer cancel()
	snap, err := readProjectWorkers(ctx, p.ID, silent)
	if err != nil || snap.Note != "" {
		// The states are unknown: nothing says a worker is unwatched.
		return result{}, err
	}
	open, discussing, qerr := openQuestions(ctx, p.ID)
	if ctx.Err() != nil {
		return result{}, nil // the readings took too long: the stop goes through
	}
	if qerr != nil {
		open, discussing = 0, 0 // unread: nothing says a question waits; the workers still count
	}
	// The watches are read again, once, after both readings: one that ended or
	// began during them must count as it stands now, for workers and questions
	// alike.
	if running, err = watch.ActiveWatches(state, p.ID); err != nil {
		return result{}, err
	}
	for _, r := range running {
		if len(r.Names) == 0 {
			return result{}, nil // a watch of the whole project runs
		}
	}
	prefixes := up.Prefixes(c.cfg, p)
	unwatched := 0
	for _, row := range watch.Awaited(snap.Rows) {
		covered := false
		for _, r := range running {
			if r.Covers(row, prefixes) {
				covered = true
				break
			}
		}
		if !covered {
			unwatched++
		}
	}
	if unwatched == 0 && open == 0 && discussing == 0 {
		return result{}, nil
	}
	return result{deny: watchGateReason(unwatched, open, discussing)}, nil
}

// watchGateReason is the gate's one sentence: the unwatched workers, the open
// questions (those that wait for the owner, and those in discussion, apart),
// or both.
func watchGateReason(unwatched, open, discussing int) string {
	const run = "run `qm watch` in the background (Bash with run_in_background) before you end your turn."
	workers := fmt.Sprintf("%d workers run", unwatched)
	if unwatched == 1 {
		workers = "1 worker runs"
	}
	qs := fmt.Sprintf("%d questions are open", open)
	if open == 1 {
		qs = "1 question is open"
	}
	switch {
	case discussing > 0 && open > 0:
		qs += fmt.Sprintf(" and %d in discussion", discussing)
	case discussing == 1:
		qs = "1 question is in discussion"
	case discussing > 1:
		qs = fmt.Sprintf("%d questions are in discussion", discussing)
	}
	switch {
	case open == 0 && discussing == 0:
		return workers + " with no qm watch to wake you when one stops: " + run
	case unwatched == 0:
		return qs + " with no qm watch to wake you when one is answered: " + run
	}
	return workers + " and " + qs + " with no qm watch to wake you when a worker stops or a question is answered: " + run
}

// listQuestions reads a project's questions; tests replace it.
var listQuestions = qstore.List

// openQuestions counts the project's open questions, those that wait for
// the owner and those in discussion apart, given up on when ctx ends. A
// folder that cannot be read is an error; a bad file among good ones is
// left out, as qm questions leaves it out.
func openQuestions(ctx context.Context, id string) (open, discussing int, err error) {
	type reply struct {
		n, d int
		err  error
	}
	done := make(chan reply, 1)
	list := listQuestions
	go func() {
		qs, bad := list(id)
		if qs == nil && len(bad) > 0 {
			done <- reply{err: bad[0]}
			return
		}
		var r reply
		for _, q := range qs {
			switch {
			case q.InDiscussion():
				r.d++
			case q.Waiting():
				r.n++
			}
		}
		done <- r
	}()
	select {
	case r := <-done:
		return r.n, r.d, r.err
	case <-ctx.Done():
		return 0, 0, ctx.Err()
	}
}

// readProjectWorkers calls ProjectWorkers, given up on when ctx ends: the
// reading goes on in its goroutine, which the process's end cleans up.
func readProjectWorkers(ctx context.Context, id string, silent time.Duration) (watch.Snapshot, error) {
	type reply struct {
		s   watch.Snapshot
		err error
	}
	done := make(chan reply, 1)
	read := ProjectWorkers
	go func() {
		s, err := read(ctx, id, silent)
		done <- reply{s, err}
	}()
	select {
	case r := <-done:
		return r.s, r.err
	case <-ctx.Done():
		return watch.Snapshot{}, ctx.Err()
	}
}

// coordinatedProject is the project the session is the coordinator of:
// QM_PROJECT_ID when set, else the project of the session's folder, as
// merge-note and qm finish find it, since a coordinator qm adopted has no qm
// environment. Either way only the session qm recorded as the project's
// coordinator counts, never the folder's other sessions.
func coordinatedProject(in Input) (up.Project, bool, error) {
	fromEnv := os.Getenv("QM_PROJECT_ID") != ""
	id, err := projectIDFor(in.CWD)
	if id == "" {
		return up.Project{}, false, err
	}
	p, ok, err := up.LoadID(id)
	if err != nil || !ok || !isProjectCoordinator(p, in.SessionID, fromEnv) {
		return up.Project{}, false, err
	}
	return p, true, nil
}

// isProjectCoordinator says whether the session is p's coordinator: the session
// qm up recorded, or the process qm up started under the coordinator's name,
// which keeps it (QM_SESSION_NAME) through /clear and a compaction while the
// session id changes. A worker has QM_ROLE and never gets here; a coordinator
// qm adopted and has not restarted has no qm environment, so only its session
// id finds it.
//
// byName allows the name fallback: only when the project came from
// QM_PROJECT_ID, the environment of a qm up coordinator. A project found from
// the folder is gated by the exact session id alone, so a side session of the
// folder with a stale QM_SESSION_NAME is never blocked.
func isProjectCoordinator(p up.Project, sessionID string, byName bool) bool {
	if p.Coordinator.ID != "" && p.Coordinator.ID == sessionID {
		return true
	}
	if !byName {
		return false
	}
	name := os.Getenv("QM_SESSION_NAME")
	return name != "" && name == p.Coordinator.Name
}
