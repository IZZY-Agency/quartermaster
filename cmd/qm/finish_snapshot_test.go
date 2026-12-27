package main

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/route"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// changeAfterMark makes the worker's tab change hands right after qm finish
// marks it done and lets the project's lock go, before it closes the tab: as
// a qm down or qm up run meanwhile would.
func changeAfterMark(t *testing.T, m *finishMachine, change func(p *up.Project)) {
	t.Helper()
	swap(t, &finishMark, func(id, where, name, want string, mustBeDone bool, stdout, stderr io.Writer) (string, int, []string, map[string]launch.SessionRef, error) {
		sid, never, marked, tabs, err := markDone(id, where, name, want, mustBeDone, stdout, stderr)
		p := loadProject(t, m.root)
		change(&p)
		if serr := up.Save(p); serr != nil {
			t.Fatal(serr)
		}
		return sid, never, marked, tabs, err
	})
}

// workerRecord logs a worker Record of m's worker w1 whose terminal session
// is launcher id.
func workerRecord(t *testing.T, m *finishMachine, launcher, id string, at time.Time) {
	t.Helper()
	p := loadProject(t, m.root)
	r := route.Record{
		Time: at, Kind: "worker", Name: "w1", Cwd: m.wt, Branch: "feature-x", Project: m.root,
		UpProject: p.ID, ClaudeSession: upWorkerID, TermLauncher: launcher, TermID: id,
		Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
	}
	if err := declog.Append(r); err != nil {
		t.Fatal(err)
	}
}

// The tab is in the worker's Record too: dropped meanwhile, it is not taken
// back from the Record and closed.
func TestFinishDoesNotTakeADroppedTabBackFromTheLog(t *testing.T) {
	m := newFinishMachine(t)
	workerRecord(t, m, "agterm", "t-w", time.Now().UTC().Add(-30*time.Minute))
	changeAfterMark(t, m, func(p *up.Project) {
		delete(p.Sessions, upWorkerID)
		p.Dropped = map[string]bool{upWorkerID: true}
	})
	if code, out, errs := runQM("finish", "w1"); code != 0 || m.closedTab() {
		t.Fatalf("code %d, calls %v\n%s\n%s", code, m.term.calls, out, errs)
	}
}

// The tab is known from the log alone: a newer Record of the worker, logged
// meanwhile, names another tab, and the old one is left open.
func TestFinishLeavesATabTheLogNoLongerNames(t *testing.T) {
	m := newFinishMachine(t)
	p := loadProject(t, m.root)
	delete(p.Sessions, upWorkerID)
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	workerRecord(t, m, "agterm", "t-w", time.Now().UTC().Add(-30*time.Minute))
	changeAfterMark(t, m, func(*up.Project) {
		workerRecord(t, m, "agterm", "t-new", time.Now().UTC().Add(-time.Minute))
	})
	code, out, errs := runQM("finish", "w1")
	if code != 0 || m.closedTab() || !strings.Contains(out, "worker w1: its agterm t-w is left alone") {
		t.Fatalf("code %d, calls %v\n%s\n%s", code, m.term.calls, out, errs)
	}
}

// A tab known from the log alone, unchanged meanwhile, is closed: the log is
// read again under the second lock.
func TestFinishClosesATabKnownFromTheLog(t *testing.T) {
	m := newFinishMachine(t)
	p := loadProject(t, m.root)
	delete(p.Sessions, upWorkerID)
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	workerRecord(t, m, "agterm", "t-w", time.Now().UTC().Add(-30*time.Minute))
	if code, out, errs := runQM("finish", "w1"); code != 0 || !m.closedTab() {
		t.Fatalf("code %d, calls %v\n%s\n%s", code, m.term.calls, out, errs)
	}
}

// A tmux window id restarts with the server: a window of the same id and
// another name, recorded meanwhile, is not the one read before.
func TestFinishLeavesATmuxWindowRecordedAgainUnderAnotherName(t *testing.T) {
	m := newFinishMachine(t)
	p := loadProject(t, m.root)
	p.Sessions[upWorkerID] = launch.SessionRef{Launcher: "tmux", ID: "@7", Name: "w1"}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	changeAfterMark(t, m, func(p *up.Project) {
		p.Sessions[upWorkerID] = launch.SessionRef{Launcher: "tmux", ID: "@7", Name: "other"}
	})
	code, out, errs := runQM("finish", "w1")
	if code != 0 || !strings.Contains(out, "worker w1: its tmux @7 is left alone: the project no longer holds it") {
		t.Fatalf("code %d, calls %v\n%s\n%s", code, m.term.calls, out, errs)
	}
}

// qm finish closes only a tab the project still holds for the worker when it
// closes: one dropped meanwhile, or replaced by another tab, is left alone.
func TestFinishSkipsATabTheProjectNoLongerHolds(t *testing.T) {
	for what, change := range map[string]func(p *up.Project){
		"dropped": func(p *up.Project) {
			delete(p.Sessions, upWorkerID)
			p.Dropped = map[string]bool{upWorkerID: true}
		},
		"replaced": func(p *up.Project) {
			p.Sessions[upWorkerID] = launch.SessionRef{Launcher: "agterm", ID: "t-new"}
		},
	} {
		t.Run(what, func(t *testing.T) {
			m := newFinishMachine(t)
			changeAfterMark(t, m, change)
			code, out, errs := runQM("finish", "w1")
			if code != 0 || !m.done(t) {
				t.Fatalf("code %d\n%s\n%s", code, out, errs)
			}
			if m.closedTab() {
				t.Errorf("a tab the project no longer holds was closed: %v", m.term.calls)
			}
			if !strings.Contains(out, "worker w1: its agterm t-w is left alone: the project no longer holds it for this worker") {
				t.Errorf("out:\n%s", out)
			}
		})
	}
}
