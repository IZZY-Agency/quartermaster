package hooks

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/paths"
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
// it would wait for run and no qm watch covers them. It refuses a stop once
// in a row (stop_hook_active lets the next one through). Anything it cannot
// read lets the stop through: a broken gate must never trap the coordinator.
func watchGate(c *call) (result, error) {
	if c.in.HookEventName != "Stop" || c.in.StopHookActive || c.in.AgentID != "" || ProjectWorkers == nil {
		return result{}, nil
	}
	id := os.Getenv("QM_PROJECT_ID")
	if id == "" {
		return result{}, nil
	}
	p, ok, err := up.LoadID(id)
	if err != nil || !ok || !isProjectCoordinator(p, c.in.SessionID) {
		return result{}, err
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
	silent, err := c.cfg.SilentThreshold()
	if err != nil {
		// qm watch refuses this config too: running it would not satisfy the gate.
		return result{}, nil
	}
	if _, err := c.cfg.CheckinInterval(); err != nil {
		return result{}, nil // the same: qm watch does not start with it
	}
	ctx, cancel := context.WithTimeout(context.Background(), watchGateTimeout)
	defer cancel()
	snap, err := readProjectWorkers(ctx, p.ID, silent)
	if err != nil || snap.Note != "" {
		// The states are unknown: nothing says a worker is unwatched.
		return result{}, err
	}
	// The watches are read again: one that ended or began during the reading of
	// the workers must count as it stands now.
	if running, err = watch.ActiveWatches(state, p.ID); err != nil {
		return result{}, err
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
	if unwatched == 0 {
		return result{}, nil
	}
	noun := "workers run"
	if unwatched == 1 {
		noun = "worker runs"
	}
	return result{deny: fmt.Sprintf(
		"%d %s with no qm watch to wake you when one stops: run `qm watch` in the background (Bash with run_in_background) before you end your turn.",
		unwatched, noun)}, nil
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

// isProjectCoordinator says whether the session is p's coordinator: the session
// qm up recorded, or the process qm up started under the coordinator's name,
// which keeps it (QM_SESSION_NAME) through /clear and a compaction while the
// session id changes. A worker has QM_ROLE and never gets here; a coordinator
// qm adopted and has not restarted has no qm environment, so it is not found.
func isProjectCoordinator(p up.Project, sessionID string) bool {
	if p.Coordinator.ID != "" && p.Coordinator.ID == sessionID {
		return true
	}
	name := os.Getenv("QM_SESSION_NAME")
	return name != "" && name == p.Coordinator.Name
}
