package hooks

import (
	"context"
	"github.com/IZZY-Agency/quartermaster/internal/config"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	qstore "github.com/IZZY-Agency/quartermaster/internal/questions"
)

// waitSetup is an attended worker named api-worker in a qm up project.
func waitSetup(t *testing.T) (cfg config.Config, project string) {
	t.Helper()
	c := setup(t)
	p := gateProject(t, nil)
	t.Setenv("QM_ROLE", "worker")
	t.Setenv("QM_SESSION_NAME", "api-worker")
	t.Setenv("QM_ATTENDED", "1")
	return c, p.ID
}

func fileOwn(t *testing.T, project, asker string) qstore.Question {
	t.Helper()
	q, err := qstore.FileBy(project, asker, qstore.Draft{Title: "Which tier?"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// A stop with an open question of the worker's own and no qm questions wait
// running is blocked once, with what to run; a waiter, a repeat stop, another
// asker's question or a quiet worker lets it through.
func TestWaitGate(t *testing.T) {
	t.Run("no waiter", func(t *testing.T) {
		cfg, project := waitSetup(t)
		fileOwn(t, project, "api-worker")
		assertReason(t, "stop", fireInput(t, cfg, "wait-gate", stopCall("Filed; waiting.", false)), waitGateReason)
	})
	t.Run("repeat stop", func(t *testing.T) {
		cfg, project := waitSetup(t)
		fileOwn(t, project, "api-worker")
		assertReason(t, "stop", fireInput(t, cfg, "wait-gate", stopCall("Filed; waiting.", true)), "")
	})
	t.Run("waiter runs", func(t *testing.T) {
		cfg, project := waitSetup(t)
		fileOwn(t, project, "api-worker")
		release, err := qstore.HoldWaiter(project, "api-worker")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		assertReason(t, "stop", fireInput(t, cfg, "wait-gate", stopCall("Filed; waiting.", false)), "")
	})
	t.Run("another asker's", func(t *testing.T) {
		cfg, project := waitSetup(t)
		fileOwn(t, project, "other-worker")
		fileOwn(t, project, "")
		assertReason(t, "stop", fireInput(t, cfg, "wait-gate", stopCall("Done.", false)), "")
	})
	t.Run("quiet worker", func(t *testing.T) {
		cfg, project := waitSetup(t)
		t.Setenv("QM_ATTENDED", "")
		fileOwn(t, project, "api-worker")
		assertReason(t, "stop", fireInput(t, cfg, "wait-gate", stopCall("Done.", false)), "")
	})
	t.Run("set aside and told", func(t *testing.T) {
		cfg, project := waitSetup(t)
		q := fileOwn(t, project, "api-worker")
		q, err := qstore.Discuss(context.Background(), project, q.ID, "", "page", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := qstore.ClaimTold(context.Background(), project, qstore.DiscussionKey(q.ID), q.Discussion.Since.UnixNano(), qstore.ByWaiter); err != nil {
			t.Fatal(err)
		}
		// In the conversation now: nothing to wait for.
		assertReason(t, "stop", fireInput(t, cfg, "wait-gate", stopCall("Let us discuss.", false)), "")
	})
}

// worker-stop runs the worker's stop gates before turn-stop: a stop a gate
// blocks leaves the turn open (the worker carries on in it, and the watch
// must not see it stopped); a stop that goes through records the turn's end.
func TestWorkerStopRecordsOnlyAStopThatGoesThrough(t *testing.T) {
	cfg, project := waitSetup(t)
	_, restore := workerTurns(t)
	defer restore()
	t.Setenv("QM_ATTENDED", "1")
	if out := fireEvent(t, cfg, "turn-start", "UserPromptSubmit", "", nil, ""); len(out) != 0 {
		t.Fatalf("turn-start printed %q", out)
	}
	fileOwn(t, project, "api-worker")
	assertReason(t, "stop", fireInput(t, cfg, "worker-stop", stopCall("Filed; waiting.", false)), waitGateReason)
	if tr, _ := ReadTurn("test-session"); !tr.Open {
		t.Fatalf("a blocked stop closed the turn: %+v", tr)
	}
	assertReason(t, "stop", fireInput(t, cfg, "worker-stop", stopCall("Filed; waiting.", true)), "")
	if tr, _ := ReadTurn("test-session"); tr.Open {
		t.Fatalf("a stop that went through left the turn open: %+v", tr)
	}
}

// Test chains: a gate that panics, and one that never returns (an abandoned
// gate must not run on after its test), each before turn-stop. Registered
// once, so no test writes the rules while a hook reads them.
func init() {
	rules["test-panic-gate"] = rule{run: func(*call) (result, error) { panic("boom") }}
	rules["test-slow-gate"] = rule{run: func(*call) (result, error) {
		<-releaseSlowGate
		return result{deny: "released"}, nil // ends the chain here
	}}
	rules["test-stop-panic"] = rule{chain: []string{"test-panic-gate", "turn-stop"}}
	rules["test-stop-slow"] = rule{chain: []string{"test-slow-gate", "turn-stop"}}
}

// releaseSlowGate is what test-slow-gate waits for; its test closes it.
var releaseSlowGate chan struct{}

// A chained rule that panics or passes the deadline is logged and passed,
// and turn-stop still records the stop: the turn never stays open for it.
func TestWorkerStopRecordsDespiteAFailingGate(t *testing.T) {
	for _, hook := range []string{"test-stop-panic", "test-stop-slow"} {
		t.Run(hook, func(t *testing.T) {
			cfg, _ := waitSetup(t)
			_, restore := workerTurns(t)
			defer restore()
			old := hookTimeout
			hookTimeout = time.Second
			t.Cleanup(func() { hookTimeout = old })
			releaseSlowGate = make(chan struct{})
			t.Cleanup(func() { close(releaseSlowGate) })
			fireEvent(t, cfg, "turn-start", "UserPromptSubmit", "", nil, "")
			fireInput(t, cfg, hook, stopCall("Done.", false))
			if tr, _ := ReadTurn("test-session"); tr.Open {
				t.Fatalf("the stop was not recorded: %+v", tr)
			}
		})
	}
}

// A damaged marks file does not open the gate: the marks read as none.
func TestWaitGateWithDamagedMarks(t *testing.T) {
	cfg, project := waitSetup(t)
	fileOwn(t, project, "api-worker")
	dir, _ := qstore.Dir(project)
	if err := os.WriteFile(filepath.Join(dir, ".told.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertReason(t, "stop", fireInput(t, cfg, "wait-gate", stopCall("Filed.", false)), waitGateReason)
}

// worker-stop is a hook, not a rule with a switch of its own.
func TestChainIsNoRule(t *testing.T) {
	if slices.Contains(Names(), "worker-stop") || !slices.Contains(Hooks(), "worker-stop") {
		t.Errorf("Names() = %v, Hooks() = %v", Names(), Hooks())
	}
}
