package up

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// hang puts fake f behind a runner that never answers the calls picks
// chooses, and shortens the launcher's default deadline, which ends them.
func hang(t *testing.T, f *fakeAgterm, d *Deps, picks func(args []string) bool) {
	t.Helper()
	prev := launch.CallDeadline
	launch.CallDeadline = 20 * time.Millisecond
	t.Cleanup(func() { launch.CallDeadline = prev })
	a := launch.Agterm{Bin: "agtermctl", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		if picks(args) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return f.run(ctx, bin, args...)
	}}
	d.Launcher, d.Lister, d.Closer, d.Pin = a, a, a, a.Pin
}

// listing picks every call that lists agterm's tabs.
func listing(args []string) bool { return args[0] == "tree" || args[0] == "window" }

// garble makes every listing through d.Lister answer what cannot be parsed.
func garble(f *fakeAgterm, d *Deps) {
	d.Lister = launch.Agterm{Bin: "agtermctl", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		if listing(args) {
			return []byte("not json"), nil
		}
		return f.run(ctx, bin, args...)
	}}
}

func opened(f *fakeAgterm) bool {
	return slices.ContainsFunc(f.verbs(), func(v string) bool { return strings.HasPrefix(v, "session new") })
}

// A recorded tab that could not be checked, at planning or right before the
// line is typed, is not replaced: nothing is started for its session, the
// record keeps the tab, and the step's error says so and what to do.
func TestUpHoldsATabThatCouldNotBeChecked(t *testing.T) {
	tab := launch.SessionRef{ID: "s-old", Name: "w-warm"}
	coord := launch.SessionRef{ID: "s-coord", Name: "repo-coord"}
	for name, c := range map[string]struct {
		// before sets the fault up before the plan's listing, after between
		// the plan and Apply.
		before, after func(t *testing.T, f *fakeAgterm, d *Deps)
		want          string
	}{
		"the first listing times out": {
			before: func(t *testing.T, f *fakeAgterm, d *Deps) { hang(t, f, d, listing) },
			want:   "agterm did not answer in",
		},
		"the tab's window is not read at planning": {
			before: func(t *testing.T, f *fakeAgterm, d *Deps) {
				f.tree, f.other = []launch.SessionRef{coord}, []launch.SessionRef{tab}
				hang(t, f, d, func(args []string) bool { return args[0] == "tree" && slices.Contains(args, "win1") })
			},
			want: "agterm did not answer in",
		},
		"the tab qm was told it runs in, the listing times out": {
			before: func(t *testing.T, f *fakeAgterm, d *Deps) {
				d.Self = []string{"s-old"}
				hang(t, f, d, listing)
			},
			want: "agterm did not answer in",
		},
		"the tab qm was told it runs in, its window is not read": {
			before: func(t *testing.T, f *fakeAgterm, d *Deps) {
				d.Self = []string{"s-old"}
				f.tree, f.other = []launch.SessionRef{coord}, []launch.SessionRef{tab}
				hang(t, f, d, func(args []string) bool { return args[0] == "tree" && slices.Contains(args, "win1") })
			},
			want: "agterm did not answer in",
		},
		"the first listing cannot be read": {
			before: func(_ *testing.T, f *fakeAgterm, d *Deps) { garble(f, d) },
			want:   "could not be checked (agterm's answer could not be read): nothing was started",
		},
		"the listing times out at the recheck": {
			after: func(t *testing.T, f *fakeAgterm, d *Deps) { hang(t, f, d, listing) },
			want:  "agterm did not answer in",
		},
		"the tab's window is not read at the recheck": {
			before: func(_ *testing.T, f *fakeAgterm, _ *Deps) {
				f.tree, f.other = []launch.SessionRef{coord}, []launch.SessionRef{tab}
			},
			after: func(_ *testing.T, f *fakeAgterm, _ *Deps) { f.otherBad = true },
			want:  "window win1 was not read",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, f, d, steps, _ := reuseWorld(t, reuseTabs, "s-old")
			if c.before != nil {
				c.before(t, f, &d)
			}
			d.Stale = PlanStale(context.Background(), &w.project, steps, d)
			if c.after != nil {
				c.after(t, f, &d)
			}
			o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-warm")
			if o.Err == nil {
				t.Fatalf("outcome %+v, want an error", o)
			}
			for _, want := range []string{"its tab (agterm s-old) could not be checked", c.want, "nothing was started", "File > Open Window"} {
				if !strings.Contains(o.Err.Error(), want) {
					t.Errorf("err %q, want %q", o.Err, want)
				}
			}
			if strings.Contains(o.Err.Error(), "may have started") {
				t.Errorf("err %q: nothing was launched", o.Err)
			}
			if strings.Contains(o.Err.Error(), "qm up --here") {
				t.Errorf("err %q: --here gives up only the coordinator's tab", o.Err)
			}
			if c.after == nil {
				if got := RenderStale(d.Stale); !strings.Contains(got, "w-warm: its tab (agterm s-old) could not be checked") || strings.Contains(got, "new tab will be opened") {
					t.Errorf("plan:\n%s", got)
				}
			}
			if opened(f) || len(f.typed) != 0 {
				t.Errorf("agtermctl calls = %v, typed %q: want nothing started", f.verbs(), f.typed)
			}
			saved, err := readProject(mustPath(t, w.project.ID))
			if got := w.project.Sessions[warmID].ID; got != "s-old" || err == nil && saved.Sessions[warmID].ID != "s-old" {
				t.Errorf("recorded tab %q, saved %q (%v): want s-old kept", got, saved.Sessions[warmID].ID, err)
			}
			if len(w.project.Starting) != 0 {
				t.Errorf("reserved: %v", w.project.Starting)
			}
		})
	}
}

// The coordinator's held line also names the way that gives its tab up, and
// with --here its recorded tab holds nothing.
func TestUpHeldCoordinator(t *testing.T) {
	for name, here := range map[string]bool{"a new tab": false, "here": true} {
		t.Run(name, func(t *testing.T) {
			w, f, d, _, _ := reuseWorld(t, reuseTabs, "s-old", "s-coord")
			steps := w.plan(t, nil, nil)
			if here {
				d.Here = func(context.Context, *Project, []string, bool) (launch.SessionRef, string) {
					return launch.SessionRef{Launcher: "agterm", ID: "s-here"}, ""
				}
			}
			hang(t, f, &d, listing)
			outs := Apply(context.Background(), &w.project, steps, d)
			i := slices.IndexFunc(outs, func(o Outcome) bool { return o.Step.Role == RoleCoordinator })
			if i < 0 || outs[i].Step.Action == Leave {
				t.Fatalf("no coordinator start in %+v", outs)
			}
			o := outs[i]
			if here {
				if o.Err != nil || !o.Here {
					t.Errorf("outcome %+v (%v), want it to start here", o, o.Err)
				}
				return
			}
			if o.Err == nil || !strings.Contains(o.Err.Error(), "could not be checked") || !strings.Contains(o.Err.Error(), "qm up --here") {
				t.Errorf("err %v, want the held line with qm up --here", o.Err)
			}
			if opened(f) {
				t.Errorf("agtermctl calls = %v, want nothing started", f.verbs())
			}
		})
	}
}

// A recheck of the old tab that could not be read made no launch call: a
// fresh start's reservation is withdrawn, its worker is not logged as
// possibly started, and the old record stays.
func TestUpUnreadRecheckIsNotAMaybeStartedLaunch(t *testing.T) {
	var logged []route.Record
	f := &fakeAgterm{ws: "repo", tree: []launch.SessionRef{{ID: "s-coord", Name: "repo-coord"}, {ID: "s-old", Name: "w-large"}}, idle: map[string]bool{"s-old": true}}
	d := upDeps(t, f, &logged)
	w := newWorld(t)
	start := now.Add(-4 * time.Hour)
	old := profiled(w, largeID, "w-large", "large", start)
	old.Session, old.Project, old.Type = "00000000-0000-4000-8000-0000000000c0", w.root, "feature"
	w.note(t, "w-large", start.Add(time.Hour))
	w.project.Sessions = map[string]launch.SessionRef{
		coordID: {Launcher: "agterm", ID: "s-coord", Name: "repo-coord"},
		largeID: {Launcher: "agterm", ID: "s-old", Name: "w-large"},
	}
	steps := w.plan(t, []route.Record{old}, []claudecode.Proc{{PID: 301, Cmd: "claude -n repo-coord"}})
	d.Stale = PlanStale(context.Background(), &w.project, steps, d)
	garble(f, &d)
	o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-large")
	if o.Step.Action != Fresh || o.Err == nil || !strings.Contains(o.Err.Error(), "could not be checked (agterm's answer could not be read): nothing was started") || strings.Contains(o.Err.Error(), "may have started") {
		t.Fatalf("outcome %+v (%v), want a fresh start held for the listing's error", o, o.Err)
	}
	if errors.Is(o.Err, launch.ErrMaybeStarted) {
		t.Errorf("err %v: no launch call was made", o.Err)
	}
	if len(w.project.Starting) != 0 || slices.ContainsFunc(logged, func(r route.Record) bool { return r.Name == "w-large" }) {
		t.Errorf("reserved %v, logged %+v: want no reservation and no Record of the worker", w.project.Starting, logged)
	}
	if got := w.project.Sessions[largeID].ID; got != "s-old" || len(f.typed) != 0 || opened(f) {
		t.Errorf("recorded tab %q, typed %q, calls %v", got, f.typed, f.verbs())
	}
}

// A step held at planning still says so, with the way out, when the running
// sessions are then not read; a session seen among those read gets no advice
// to start it.
func TestUpHeldLineSurvivesAnUnreadLiveList(t *testing.T) {
	for name, c := range map[string]struct {
		role    Role
		running string
		held    bool
	}{
		"a worker":                 {role: RoleWorker, held: true},
		"the coordinator":          {role: RoleCoordinator, held: true},
		"a worker seen running":    {role: RoleWorker, running: warmID},
		"the coordinator, running": {role: RoleCoordinator, running: coordID},
	} {
		t.Run(name, func(t *testing.T) {
			w, f, d, steps, _ := reuseWorld(t, reuseTabs, "s-old", "s-coord")
			if c.role == RoleCoordinator {
				steps = w.plan(t, nil, nil)
			}
			hang(t, f, &d, listing)
			d.Stale = PlanStale(context.Background(), &w.project, steps, d)
			d.Live = func() (map[string]claudecode.LiveSession, error) {
				live := map[string]claudecode.LiveSession{}
				if c.running != "" {
					live[c.running] = claudecode.LiveSession{PID: 999}
				}
				return live, errors.New("ps failed")
			}
			outs := Apply(context.Background(), &w.project, steps, d)
			i := slices.IndexFunc(outs, func(o Outcome) bool { return o.Step.Role == c.role })
			if i < 0 || outs[i].Err == nil {
				t.Fatalf("outcomes %+v, want an error for the %s", outs, c.role)
			}
			got := outs[i].Err.Error()
			if !strings.Contains(got, "ps failed") {
				t.Errorf("err %q, want the read's error", got)
			}
			for _, want := range []string{"could not be checked", "agterm did not answer in", "File > Open Window"} {
				if strings.Contains(got, want) != c.held {
					t.Errorf("err %q: has %q = %v, want %v", got, want, !c.held, c.held)
				}
			}
			if strings.Contains(got, "qm up --here") != (c.held && c.role == RoleCoordinator) {
				t.Errorf("err %q: wrong way out", got)
			}
			if opened(f) || len(f.typed) != 0 {
				t.Errorf("agtermctl calls = %v, want nothing started", f.verbs())
			}
		})
	}
}

// A listing that reads every window and does not show the tab says it is
// gone: a new tab is opened, at planning and at the recheck.
func TestUpOpensANewTabForAGoneTab(t *testing.T) {
	gone := []launch.SessionRef{{ID: "s-coord", Name: "repo-coord"}}
	for name, atRecheck := range map[string]bool{"at planning": false, "at the recheck": true} {
		t.Run(name, func(t *testing.T) {
			w, f, d, steps, _ := reuseWorld(t, reuseTabs, "s-old")
			if !atRecheck {
				f.tree = gone
			}
			d.Stale = PlanStale(context.Background(), &w.project, steps, d)
			f.tree = gone
			o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-warm")
			if o.Err != nil || o.Ref.ID != "s-1" {
				t.Errorf("outcome %+v (%v), want a new tab", o, o.Err)
			}
		})
	}
}

// A launch line typed into a tab and not answered is followed up like any
// typed line: the step's error says whether Claude started there.
func TestUpTypedLineNotAnsweredIsFollowedUp(t *testing.T) {
	for name, c := range map[string]struct {
		starts, unread bool
		want           string
	}{
		"claude starts":                         {starts: true, want: "; claude started there"},
		"it never does":                         {want: "; claude did not start there"},
		"the running sessions are not all read": {unread: true, want: "; qm could not tell whether claude started there"},
		"claude is among those read":            {starts: true, unread: true, want: "; claude started there"},
	} {
		t.Run(name, func(t *testing.T) {
			w, f, d, steps, _ := reuseWorld(t, reuseTabs, "s-old")
			typed := false
			hang(t, f, &d, func(args []string) bool {
				if args[0] == "session" && args[1] == "type" {
					typed = true
					return true
				}
				return false
			})
			d.Live = func() (map[string]claudecode.LiveSession, error) {
				var live map[string]claudecode.LiveSession
				if typed && c.starts {
					live = map[string]claudecode.LiveSession{warmID: {PID: 999}}
				}
				if typed && c.unread {
					return live, errors.New("ps failed")
				}
				return live, nil
			}
			d.Sleep, d.ReuseWait = func(time.Duration) {}, time.Second
			o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-warm")
			if o.Err == nil {
				t.Fatalf("outcome %+v, want an error", o)
			}
			for _, want := range []string{"agterm did not answer in", "may have received the launch line", c.want} {
				if !strings.Contains(o.Err.Error(), want) {
					t.Errorf("err %q, want %q", o.Err, want)
				}
			}
			if opened(f) {
				t.Errorf("agtermctl calls = %v, want no new tab", f.verbs())
			}
			if got := w.project.Sessions[warmID].ID; got != "s-old" {
				t.Errorf("recorded tab %q, want s-old", got)
			}
		})
	}
}

// qm down's preview says that agterm did not answer for a tab it could not
// look for because of that.
func TestDownListingNamesTheTimeout(t *testing.T) {
	p, steps := downFixture(t)
	f := &fakeAgterm{ws: "proj", tree: []launch.SessionRef{{ID: "t-c"}}, other: []launch.SessionRef{{ID: "t-w1"}}}
	var d Deps
	hang(t, f, &d, func(args []string) bool { return args[0] == "tree" && slices.Contains(args, "win1") })
	listed := DownListing(context.Background(), p, agtermTerms{d.Lister.(launch.Agterm)})
	ok, why := WillClose(steps[0], p.Sessions["w1"], listed)
	if ok || !strings.Contains(why, "not known") || !strings.Contains(why, "agterm did not answer in") {
		t.Errorf("WillClose = %v, %q; want not known, for no answer", ok, why)
	}
}
