package hooks

import (
	"os"

	qstore "github.com/IZZY-Agency/quartermaster/internal/questions"
)

// waitGateReason is what an attended worker reads when it stops with a
// question of its own open on the list and nothing waiting for its answer.
const waitGateReason = "A question you filed is open on the list and nothing waits for its answer: run `qm questions wait` in the background (Bash with run_in_background). It ends when the owner answers or sets it aside, and its output wakes you."

// waitGate blocks an attended worker's stop once (#186) while a question it
// filed waits for the owner (open, and not a set-aside already told to it)
// and no qm questions wait of its holds the waiter lock: without one the
// answer reaches no one in this session. A repeat stop, a sub-agent's, a
// quiet worker's and any failure to read pass.
func waitGate(c *call) (result, error) {
	if c.in.HookEventName != "Stop" || c.in.StopHookActive || c.in.AgentID != "" || !attendedWorker() {
		return result{}, nil
	}
	name := os.Getenv("QM_SESSION_NAME")
	if !qstore.ValidAsker(name) {
		return result{}, nil
	}
	project, err := projectIDFor(c.in.CWD)
	if err != nil || project == "" {
		return result{}, err
	}
	if qstore.WaiterRuns(project, name) {
		return result{}, nil
	}
	qs, _ := qstore.List(project)
	// Marks that cannot be read count as none: the gate still asks for a wait.
	told, _ := qstore.Told(project)
	for _, q := range qs {
		if q.Asker != name || q.State != qstore.StateOpen {
			continue
		}
		if q.InDiscussion() && hasTold(told, qstore.DiscussionKey(q.ID), q.Discussion.Since.UnixNano()) {
			continue // in this conversation now
		}
		return result{deny: waitGateReason, mode: c.mode, rule: "wait-gate"}, nil
	}
	return result{}, nil
}

// hasTold says whether key is told for stamp in marks (nil: none).
func hasTold(marks qstore.ToldMarks, key string, stamp int64) bool {
	_, ok := marks.Get(key, stamp)
	return ok
}
