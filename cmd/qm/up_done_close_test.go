package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// rowsOf makes qm up done read worker upWorkerID in state.
func rowsOf(t *testing.T, state watch.State, cwd string) {
	t.Helper()
	swap(t, &upDoneRows, func(string, []string) (map[string]watch.Row, error) {
		return map[string]watch.Row{upWorkerID: {Name: "w1", SessionID: upWorkerID, State: state, Cwd: cwd}}, nil
	})
}

func TestUpDoneClosesTheTab(t *testing.T) {
	m := newFinishMachine(t)
	rowsOf(t, watch.Stopped, m.wt)
	code, out, errs := runQM("up", "done", "w1")
	if code != 0 || !strings.Contains(out, "marked w1 done") || !strings.Contains(out, "worker w1: closed agterm t-w") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	if !m.done(t) || !m.closedTab() {
		t.Errorf("done %v, closed %v", m.done(t), m.closedTab())
	}
}

func TestUpDoneLeavesAWorkingWaitingOrSilentWorkerOpen(t *testing.T) {
	for _, state := range []watch.State{watch.Working, watch.Waiting, watch.Silent} {
		m := newFinishMachine(t)
		rowsOf(t, state, m.wt)
		code, out, errs := runQM("up", "done", "w1")
		want := "its terminal session is left open: the worker is " + string(state)
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: exit %d, out %q, err %q", state, code, out, errs)
		}
		if !m.done(t) || m.closedTab() {
			t.Errorf("%s: done %v, closed %v", state, m.done(t), m.closedTab())
		}
	}
}

func TestUpDoneLeavesATabOpenWhenItsStateIsNotRead(t *testing.T) {
	for _, state := range []watch.State{watch.Unknown} {
		m := newFinishMachine(t)
		rowsOf(t, state, m.wt)
		code, out, _ := runQM("up", "done", "w1")
		if code != 0 || !strings.Contains(out, "left open: its state is not known") || !m.done(t) || m.closedTab() {
			t.Errorf("exit %d, out %q, done %v, closed %v", code, out, m.done(t), m.closedTab())
		}
	}
}

func TestUpDoneLeavesATabThatRunsSomethingElse(t *testing.T) {
	m := newFinishMachine(t)
	rowsOf(t, watch.Stopped, m.wt)
	m.term.idle = nil // t-w runs something that is no idle shell
	code, out, errs := runQM("up", "done", "w1")
	if code != 0 || !strings.Contains(out, "left open: it now runs something else") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	if !m.done(t) || m.closedTab() {
		t.Errorf("done %v, closed %v", m.done(t), m.closedTab())
	}
}

func TestUpDoneWithoutATerminalSession(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w1")
	code, out, errs := runQM("up", "done", "w1")
	if code != 0 || !strings.Contains(out, "marked w1 done") || !strings.Contains(out, "no terminal session recorded") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
}

func TestUpDoneKeepOpen(t *testing.T) {
	for _, args := range [][]string{{"up", "done", "--keep-open", "w1"}, {"up", "done", "w1", "--keep-open"}} {
		m := newFinishMachine(t)
		rowsOf(t, watch.Stopped, m.wt)
		code, out, errs := runQM(args...)
		if code != 0 || !strings.Contains(out, "marked w1 done") || strings.Contains(out, "closed") {
			t.Errorf("%q: exit %d, out %q, err %q", args, code, out, errs)
		}
		if !m.done(t) || m.closedTab() {
			t.Errorf("%q: done %v, closed %v", args, m.done(t), m.closedTab())
		}
	}
}

func TestUpDoneKeepsTheMarkWhenTheCloseFails(t *testing.T) {
	m := newFinishMachine(t)
	rowsOf(t, watch.Stopped, m.wt)
	m.term.failClose = true
	code, out, errs := runQM("up", "done", "w1")
	if code != 0 || !strings.Contains(out, "marked w1 done") || !strings.Contains(errs, "session close failed") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	if !m.done(t) {
		t.Error("the mark was lost")
	}
}

func TestUpDoneKeepsTheMarkWhenTheStateIsNotRead(t *testing.T) {
	m := newFinishMachine(t)
	swap(t, &upDoneRows, func(string, []string) (map[string]watch.Row, error) { return nil, errors.New("ps: failed") })
	code, out, errs := runQM("up", "done", "w1")
	if code != 0 || !strings.Contains(out, "left open: its state was not read") || !m.done(t) || m.closedTab() {
		t.Errorf("exit %d, out %q, err %q, done %v, closed %v", code, out, errs, m.done(t), m.closedTab())
	}
}

func TestUpDoneTakesOneNameAndKeepOpen(t *testing.T) {
	for _, args := range [][]string{{"up", "done"}, {"up", "done", "-x", "w1"}, {"up", "done", "w1", "w2"}, {"up", "done", "--keep-open"}} {
		if code, _, errs := runQM(args...); code != 2 || !strings.Contains(errs, "usage:") {
			t.Errorf("%q: exit %d, err %q", args, code, errs)
		}
	}
}

// A coordinator marks a worker done before it merges: qm finish then still
// proves the merge, closes the tab and cleans up.
func TestFinishWorksOnAWorkerAlreadyMarkedDone(t *testing.T) {
	m := newFinishMachine(t)
	if code, out, errs := runQM("up", "done", "--keep-open", "w1"); code != 0 {
		t.Fatalf("up done: exit %d, out %q, err %q", code, out, errs)
	}
	if !m.done(t) || m.closedTab() {
		t.Fatalf("done %v, closed %v", m.done(t), m.closedTab())
	}
	code, out, errs := runQM("finish", "w1")
	if code != 0 || !strings.Contains(out, "worker w1: closed agterm t-w") || !strings.Contains(out, "worktree "+m.wt+": removed") || !strings.Contains(out, "branch feature-x: deleted") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	if !m.closedTab() || isDirT(m.wt) || m.branchThere(t) || m.remoteThere(t) {
		t.Errorf("closed %v, worktree there %v, branch there %v, remote there %v", m.closedTab(), isDirT(m.wt), m.branchThere(t), m.remoteThere(t))
	}
}

// A worker that is gone, or that the unfinished workers do not list, has its
// tab closed in an idle shell only, even when its session is seen running.
func TestUpDoneClosesAGoneWorkersIdleShellOnly(t *testing.T) {
	for _, listed := range []bool{true, false} {
		m := newFinishMachine(t)
		swap(t, &upDoneRows, func(string, []string) (map[string]watch.Row, error) {
			if !listed {
				return map[string]watch.Row{}, nil
			}
			return map[string]watch.Row{upWorkerID: {SessionID: upWorkerID, State: watch.Gone}}, nil
		})
		swap(t, &finishLive, func() (map[string]bool, error) { return map[string]bool{upWorkerID: true}, nil })
		m.term.idle = nil // t-w runs something: not an idle shell
		code, out, errs := runQM("up", "done", "w1")
		if code != 0 || !strings.Contains(out, "left open: it now runs something else") || !m.done(t) || m.closedTab() {
			t.Errorf("listed %v: exit %d, out %q, err %q, done %v, closed %v", listed, code, out, errs, m.done(t), m.closedTab())
		}
	}
}
