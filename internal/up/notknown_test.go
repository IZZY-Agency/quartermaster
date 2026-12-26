package up

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// errPartialRead is what agterm's listing says when a window was not read.
var errPartialRead = fmt.Errorf("agterm: %w: window win1 was not read: tree failed", launch.ErrPartial)

// A tab not found while a window was not read is not known, never gone: qm
// down neither closes it nor drops it, and says why; the tabs found are
// closed as usual.
func TestDownTabNotFoundInAPartialListingIsKept(t *testing.T) {
	p, steps := downFixture(t)
	steps[2].Action = Leave // w2 runs: a tab not found must not be taken for gone
	c := &fakeCloser{p: p, unlisted: map[string]bool{"t-w2": true}, partial: errPartialRead}
	outs := Down(context.Background(), p, steps, c, false)
	if got := strings.Join(c.closed, ","); got != "t-w1,t-c" {
		t.Errorf("closed %s, want the tabs found", got)
	}
	var w2 *Outcome
	for i := range outs {
		if outs[i].Step.Name == "w2" {
			w2 = &outs[i]
		}
	}
	if w2 == nil || w2.Err == nil || !strings.Contains(w2.Err.Error(), "window win1 was not read") || !strings.Contains(w2.Err.Error(), "not closed") {
		t.Fatalf("w2 outcome %+v, want an error that says it is not known", w2)
	}
	if _, ok := p.Sessions["w2"]; !ok {
		t.Errorf("w2's tab dropped: %v", p.Sessions)
	}
	if _, closed := p.Closed["w2"]; closed {
		t.Errorf("w2 recorded as closed")
	}
	got, err := readProject(mustPath(t, p.ID))
	if err != nil || got.Sessions["w2"].ID != "t-w2" {
		t.Errorf("saved sessions %v, %v: want w2's tab kept", got.Sessions, err)
	}
}

// What qm down shows before it asks: a tab not found in a partial listing is
// not said to be gone.
func TestDownListingOfAPartialListingSaysNotGone(t *testing.T) {
	p, steps := downFixture(t)
	c := &fakeCloser{p: p, unlisted: map[string]bool{"t-w2": true}, split: map[string]bool{"t-w1": true}, partial: errPartialRead}
	listed := DownListing(context.Background(), p, c)
	if ok, why := WillClose(steps[2], p.Sessions["w2"], listed); ok || !strings.Contains(why, "not known") {
		t.Errorf("unseen: WillClose = %v, %q; want not known", ok, why)
	}
	// A tab the partial listing shows is judged as usual: split, left open.
	if ok, why := WillClose(steps[0], p.Sessions["w1"], listed); ok || why != LeftOpen {
		t.Errorf("seen split: WillClose = %v, %q", ok, why)
	}
}

// qm finish and qm up done: the same.
func TestCloseFinishedTabNotFoundInAPartialListingIsKept(t *testing.T) {
	p, steps := downFixture(t)
	fc := &fakeCloser{p: p, unlisted: map[string]bool{"t-w1": true}, partial: errPartialRead}
	if _, err := CloseFinished(context.Background(), p, steps[0], p.Sessions["w1"], fc); err == nil || !strings.Contains(err.Error(), "window win1 was not read") {
		t.Errorf("err %v, want one that says the tab is not known", err)
	}
	if _, still := p.Sessions["w1"]; !still || len(fc.closed) != 0 {
		t.Errorf("ref dropped or tab closed: %v, closed %v", p.Sessions, fc.closed)
	}
	// Found in the windows read: closed.
	fc = &fakeCloser{p: p, partial: errPartialRead}
	if _, err := CloseFinished(context.Background(), p, steps[0], p.Sessions["w1"], fc); err != nil || !slices.Equal(fc.closed, []string{"t-w1"}) {
		t.Errorf("found tab: err %v, closed %v", err, fc.closed)
	}
}

// qm up: a recorded tab in another window is found by its id and reused when
// idle, whatever workspace it is in.
func TestUpReusesAnIdleTabInAnotherWindow(t *testing.T) {
	w, f, d, steps, _ := reuseWorld(t, []launch.SessionRef{{ID: "s-coord", Name: "repo-coord"}}, "s-old")
	f.other = []launch.SessionRef{{ID: "s-old", Name: "w-warm"}}
	o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-warm")
	if o.Err != nil || o.Ref.ID != "s-old" {
		t.Fatalf("outcome %+v, want the tab in the other window reused", o)
	}
	if len(f.typed) == 0 {
		t.Errorf("nothing typed into the reused tab: %v", f.calls)
	}
}

// qm up: a recorded tab not found while a window was not read is neither
// reused nor dropped from the state, and its session is not started (decision
// 52); the plan says why.
func TestUpTabNotFoundInAPartialListingIsKept(t *testing.T) {
	var logged []route.Record
	f := &fakeAgterm{ws: "repo", tree: []launch.SessionRef{{ID: "s-coord", Name: "repo-coord"}}, otherBad: true}
	d := upDeps(t, f, &logged)
	w := newWorld(t)
	w.project.Sessions = map[string]launch.SessionRef{
		coordID: {Launcher: "agterm", ID: "s-coord"},
		"gone":  {Launcher: "agterm", ID: "s-old"},
		warmID:  {Launcher: "agterm", ID: "s-warm-old"}, // the worker about to start
	}
	recs := []route.Record{profiled(w, warmID, "w-warm", "warm", now.Add(-time.Hour))}
	steps := w.plan(t, recs, []claudecode.Proc{{PID: 301, Cmd: "claude -n repo-coord"}})
	sp := PlanStale(context.Background(), &w.project, steps, d)
	outs := Apply(context.Background(), &w.project, steps, d)
	if _, ok := w.project.Sessions["gone"]; !ok {
		t.Errorf("a tab that may be in the unread window was dropped: %v", w.project.Sessions)
	}
	if !slices.ContainsFunc(sp.Notes, func(n string) bool {
		return strings.Contains(n, "s-warm-old) could not be checked") && strings.Contains(n, "window win1 was not read")
	}) {
		t.Errorf("the plan does not say a window was not read: notes %q warn %v", sp.Notes, sp.Warn)
	}
	if len(sp.Reuse) != 0 || len(sp.Close) != 0 {
		t.Errorf("acted on a tab not known: %+v", sp)
	}
	// The worker's own old tab is neither typed into nor closed, no new one is
	// opened, and the state keeps it.
	if len(f.typed) != 0 || slices.ContainsFunc(f.verbs(), func(v string) bool {
		return strings.HasPrefix(v, "session new") || v == "session close s-warm-old"
	}) {
		t.Errorf("something was started or touched: typed %q, calls %v", f.typed, f.verbs())
	}
	if got := w.project.Sessions[warmID]; got.ID != "s-warm-old" {
		t.Errorf("the worker's ref is %+v, want its recorded tab s-warm-old", got)
	}
	if o := outcomeOf(t, outs, "w-warm"); o.Err == nil || !strings.Contains(o.Err.Error(), "nothing was started") {
		t.Errorf("outcome %+v, want it not started", o)
	}
}

// A session resumed by hand while qm up asked keeps its recorded tab when the
// tab was not found but a window was not read.
func TestUpLeftStepKeepsATabNotFoundInAPartialListing(t *testing.T) {
	w, f, d, steps, _ := reuseWorld(t, []launch.SessionRef{{ID: "s-coord", Name: "repo-coord"}}, "s-old")
	f.otherBad = true
	d.Live, _ = liveSeq(map[string]claudecode.LiveSession{warmID: {PID: 999}})
	o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-warm")
	if o.Step.Action != Leave {
		t.Fatalf("outcome %+v, want a leave", o)
	}
	if _, ok := w.project.Sessions[warmID]; !ok {
		t.Errorf("the ref of a tab that may be in the unread window was dropped: %v", w.project.Sessions)
	}
}

// A tab found in the windows read is reused even when another window was not
// read.
func TestUpReusesATabFoundInAPartialListing(t *testing.T) {
	w, f, d, steps, _ := reuseWorld(t, []launch.SessionRef{{ID: "s-coord", Name: "repo-coord"}, {ID: "s-old", Name: "w-warm"}}, "s-old")
	f.otherBad = true
	o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-warm")
	if o.Err != nil || o.Ref.ID != "s-old" {
		t.Fatalf("outcome %+v, want the tab found reused", o)
	}
}

// qm finish and qm up done close a finished worker's tab wherever it is: in
// another workspace of another window.
func TestCloseFinishedFindsATabInAnotherWindow(t *testing.T) {
	p, steps := downFixture(t)
	f := &fakeAgterm{ws: "proj", tree: []launch.SessionRef{{ID: "t-c"}}, other: []launch.SessionRef{{ID: "t-w1"}}, idle: map[string]bool{"t-w1": true}}
	a := launch.Agterm{Bin: "agtermctl", Run: f.run}
	step := steps[0]
	step.Action = Resume // finished: not running, its tab an idle shell
	if _, err := CloseFinished(context.Background(), p, step, p.Sessions["w1"], agtermTerms{a}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.verbs(), "session close t-w1") {
		t.Errorf("calls %v, want t-w1 closed", f.verbs())
	}
	if _, ok := p.Sessions["w1"]; ok {
		t.Errorf("closed tab still recorded")
	}
}

// A tab with companions is never closed: agterm closes them with it.
func TestClosableLeavesATabWithCompanions(t *testing.T) {
	s := Step{Candidate: Candidate{SessionID: "w1"}, Action: Resume}
	if closable(s, launch.SessionRef{Launcher: "agterm", ID: "t", Idle: true, Companions: true}) {
		t.Error("a parent tab is closable")
	}
}

// A split tab is never reused (the line would go to one pane of several),
// whichever window it is in.
func TestUpDoesNotReuseASplitTab(t *testing.T) {
	w, f, d, steps, _ := reuseWorld(t, []launch.SessionRef{{ID: "s-coord", Name: "repo-coord"}}, "s-old")
	f.other = []launch.SessionRef{{ID: "s-old", Name: "w-warm"}}
	f.split = map[string]bool{"s-old": true}
	sp := PlanStale(context.Background(), &w.project, steps, d)
	if _, ok := sp.Reuse[warmID]; ok {
		t.Errorf("a split tab planned for reuse: %+v", sp)
	}
}
