package up

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

// tmuxFixture is downFixture with every session in tmux windows of the
// project's tmux session.
func tmuxFixture(t *testing.T) (*Project, []Step) {
	t.Helper()
	p, steps := downFixture(t)
	p.Launcher = "tmux"
	for id, ref := range p.Sessions {
		ref.Launcher, ref.ID = "tmux", "@"+ref.ID
		p.Sessions[id] = ref
	}
	if err := Save(*p); err != nil {
		t.Fatal(err)
	}
	return p, steps
}

// Under tmux a listing that fails says so in the words qm always used: the
// workspace, the project's tmux session, was not listed.
func TestTmuxListingFailureKeepsItsWords(t *testing.T) {
	p, steps := tmuxFixture(t)
	c := &fakeCloser{p: p, listErr: errors.New("no server")}
	for _, o := range Down(context.Background(), p, steps, c, false) {
		if o.Err == nil || !strings.Contains(o.Err.Error(), "not closed: the workspace proj was not listed: no server") {
			t.Errorf("%s: err %v", o.Step.Name, o.Err)
		}
	}

	p, steps = tmuxFixture(t)
	c = &fakeCloser{p: p, laterErr: errors.New("no server")}
	for _, o := range Down(context.Background(), p, steps, c, false) {
		if o.Err == nil || !strings.Contains(o.Err.Error(), "not closed: the workspace proj was not listed again: no server") {
			t.Errorf("again: %s: err %v", o.Step.Name, o.Err)
		}
	}

	p, steps = tmuxFixture(t)
	c = &fakeCloser{p: p, listErr: errors.New("no server")}
	if _, err := CloseFinished(context.Background(), p, steps[0], p.Sessions["w1"], c); err == nil || err.Error() != "tmux @t-w1 not closed: the workspace proj was not listed: no server" {
		t.Errorf("CloseFinished: err %v", err)
	}
}

// earlier is the close marker an earlier qm down left on w2.
var earlier = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)

// seedMarker gives w2 the earlier close marker, saved.
func seedMarker(t *testing.T, p *Project) {
	t.Helper()
	p.Closed = map[string]time.Time{"w2": earlier}
	p.DownAt = earlier
	if err := Save(*p); err != nil {
		t.Fatal(err)
	}
}

// checkMarker says whether w2's close marker is exactly the earlier one, in
// memory and saved; with none, that w2 has none.
func checkMarker(t *testing.T, p *Project, want bool) {
	t.Helper()
	got, err := readProject(mustPath(t, p.ID))
	if err != nil {
		t.Fatal(err)
	}
	for where, closed := range map[string]map[string]time.Time{"in memory": p.Closed, "saved": got.Closed} {
		at, ok := closed["w2"]
		switch {
		case want && (!ok || !at.Equal(earlier)):
			t.Errorf("%s: w2's marker %v (%v), want the earlier one %v", where, at, ok, earlier)
		case !want && ok:
			t.Errorf("%s: w2 recorded as closed at %v though its tab is not known", where, at)
		}
	}
}

// A stopped worker whose tab a partial listing does not show keeps exactly
// the close marker an earlier qm down left, in memory and saved.
func TestDownTabNotKnownKeepsItsEarlierMarker(t *testing.T) {
	p, steps := downFixture(t) // w2 is a resume step: stopped, not running
	seedMarker(t, p)
	c := &fakeCloser{p: p, unlisted: map[string]bool{"t-w2": true}, partial: errPartialRead}
	Down(context.Background(), p, steps, c, false)
	checkMarker(t, p, true)
}

// With no earlier marker, a tab not known gets none, in memory and saved.
func TestDownTabNotKnownWithNoMarkerGetsNone(t *testing.T) {
	p, steps := downFixture(t)
	c := &fakeCloser{p: p, unlisted: map[string]bool{"t-w2": true}, partial: errPartialRead}
	Down(context.Background(), p, steps, c, false)
	checkMarker(t, p, false)
}

// savedAtRelist reads the saved project when Down lists agterm the second
// time (right before a close): what a qm down interrupted then leaves.
type savedAtRelist struct {
	*fakeCloser
	t     *testing.T
	calls int
	saved *Project
}

func (s *savedAtRelist) Sessions(ctx context.Context, launcher, ws string) ([]launch.SessionRef, error) {
	s.calls++
	if s.calls == 2 {
		got, err := readProject(mustPath(s.t, s.p.ID))
		if err != nil {
			s.t.Fatal(err)
		}
		s.saved = &got
	}
	return s.fakeCloser.Sessions(ctx, launcher, ws)
}

// A tab not known never gets this run's marker, even in the state saved
// before the first close: a qm down interrupted there leaves the earlier one.
func TestDownTabNotKnownGetsNoMarkerBeforeTheCloses(t *testing.T) {
	for _, seeded := range []bool{true, false} {
		p, steps := downFixture(t)
		if seeded {
			seedMarker(t, p)
		}
		s := &savedAtRelist{fakeCloser: &fakeCloser{p: p, unlisted: map[string]bool{"t-w2": true}, partial: errPartialRead}, t: t}
		Down(context.Background(), p, steps, s, false)
		if s.saved == nil {
			t.Fatal("agterm was not listed again")
		}
		at, ok := s.saved.Closed["w2"]
		if seeded && (!ok || !at.Equal(earlier)) || !seeded && ok {
			t.Errorf("seeded %v: saved before the closes: w2's marker %v (%v)", seeded, at, ok)
		}
	}
}

// The preview: a launcher whose listing failed closes nothing, so its tabs
// are shown as not known, not as closing.
func TestDownListingFailedIsNotKnown(t *testing.T) {
	p, steps := downFixture(t)
	listed := DownListing(context.Background(), p, &fakeCloser{p: p, listErr: errors.New("agtermctl: no reply")})
	if ok, why := WillClose(steps[2], p.Sessions["w2"], listed); ok || !strings.Contains(why, "not known") || !strings.Contains(why, "agtermctl: no reply") {
		t.Errorf("WillClose = %v, %q; want not known, and why", ok, why)
	}
}

// hides is what a tab gains between two reads: a hidden split or a companion.
var hides = map[string]func(f *fakeAgterm, id string){
	"a hidden split": func(f *fakeAgterm, id string) { f.split = map[string]bool{id: true} },
	"a companion":    func(f *fakeAgterm, id string) { f.companion = map[string]bool{id: true} },
}

// qm up types into a recorded idle tab only if the read right before still
// shows it alone in its tab: one that gained a split or a companion since
// the plan is neither typed into nor closed.
func TestUpTabChangedBeforeTheTypeIsLeftAlone(t *testing.T) {
	for what, change := range hides {
		t.Run(what, func(t *testing.T) {
			w, f, d, steps, _ := reuseWorld(t, reuseTabs, "s-old")
			f.onTree = func(before int) {
				if before == 1 { // the plan read the tree; the read before typing changes
					change(f, "s-old")
				}
			}
			o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-warm")
			if len(f.typed) != 0 || slices.Contains(f.verbs(), "session close s-old") {
				t.Errorf("typed %q, calls %v: the changed tab was touched", f.typed, f.verbs())
			}
			if o.Ref.ID == "s-old" {
				t.Errorf("outcome %+v: started in the changed tab", o)
			}
		})
	}
}

// qm up's fallback: typing failed, a new tab was opened, and the old tab is
// closed only if the read right before still shows it alone in its tab.
func TestUpFallbackLeavesATabChangedSince(t *testing.T) {
	for what, change := range hides {
		t.Run(what, func(t *testing.T) {
			w, f, d, steps, _ := reuseWorld(t, reuseTabs, "s-old")
			f.typeFail = 2
			f.onTree = func(before int) {
				if before == 2 { // plan, before typing; the read before the close changes
					change(f, "s-old")
				}
			}
			o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-warm")
			if o.Ref.ID != "s-1" {
				t.Fatalf("outcome %+v, want the new tab", o)
			}
			if slices.Contains(f.verbs(), "session close s-old") {
				t.Errorf("calls %v: the changed tab was closed", f.verbs())
			}
			if !strings.Contains(o.Ref.Warning, "stale session s-old not closed") {
				t.Errorf("warning %q, want one that says the old tab was left", o.Ref.Warning)
			}
		})
	}
}

// qm finish and qm up done (CloseFinished): a tab that gained a split or a
// companion after an earlier read is not closed.
func TestCloseFinishedLeavesATabChangedSince(t *testing.T) {
	for what, change := range hides {
		t.Run(what, func(t *testing.T) {
			p, steps := downFixture(t)
			f := &fakeAgterm{ws: "proj", tree: []launch.SessionRef{{ID: "t-c"}, {ID: "t-w1"}}, idle: map[string]bool{"t-w1": true}}
			f.onTree = func(before int) {
				if before == 1 {
					change(f, "t-w1")
				}
			}
			terms := agtermTerms{launch.Agterm{Bin: "agtermctl", Run: f.run}}
			step := steps[0]
			step.Action = Resume // finished: not running, its tab an idle shell
			if ok, _ := WillClose(step, p.Sessions["w1"], DownListing(context.Background(), p, terms)); !ok {
				t.Fatal("the first read does not show a closable tab")
			}
			got, err := CloseFinished(context.Background(), p, step, p.Sessions["w1"], terms)
			if err != nil || !IsLeftOpen(got.Warning) {
				t.Errorf("CloseFinished = %+v, %v; want it left open", got, err)
			}
			if slices.Contains(f.verbs(), "session close t-w1") {
				t.Errorf("calls %v: the changed tab was closed", f.verbs())
			}
		})
	}
}

// State of an older qm (DownAt, no Closed): a tab not known keeps the close
// that DownAt records for a session started before it.
func TestDownTabNotKnownKeepsAnOlderQMsClose(t *testing.T) {
	p, steps := downFixture(t)
	p.DownAt, p.Closed = earlier, nil
	for i := range steps {
		steps[i].Started = earlier.Add(-time.Hour)
	}
	if err := Save(*p); err != nil {
		t.Fatal(err)
	}
	c := &fakeCloser{p: p, unlisted: map[string]bool{"t-w2": true}, partial: errPartialRead}
	Down(context.Background(), p, steps, c, false)
	checkMarker(t, p, true)
}

// tmuxAfterSave says whether the project was saved by this qm down when tmux
// is listed.
type tmuxAfterSave struct {
	*fakeCloser
	t     *testing.T
	saved []bool
}

func (s *tmuxAfterSave) Sessions(ctx context.Context, launcher, ws string) ([]launch.SessionRef, error) {
	if launcher == "tmux" {
		got, err := readProject(mustPath(s.t, s.p.ID))
		if err != nil {
			s.t.Fatal(err)
		}
		s.saved = append(s.saved, !got.DownAt.IsZero())
	}
	return s.fakeCloser.Sessions(ctx, launcher, ws)
}

// In a project with tabs and tmux windows, tmux is listed where it always
// was: after the state is saved, right before the closes; only agterm is
// listed before the save.
func TestDownListsTmuxAfterTheSave(t *testing.T) {
	p, steps := downFixture(t)
	p.Sessions["w2"] = launch.SessionRef{Launcher: "tmux", ID: "@2", Name: "w2"}
	if err := Save(*p); err != nil {
		t.Fatal(err)
	}
	s := &tmuxAfterSave{fakeCloser: &fakeCloser{p: p}, t: t}
	Down(context.Background(), p, steps, s, false)
	if len(s.saved) == 0 || slices.Contains(s.saved, false) {
		t.Errorf("tmux listed before the save: %v", s.saved)
	}
}
