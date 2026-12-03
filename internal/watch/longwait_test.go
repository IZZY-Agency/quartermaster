package watch

import (
	"strings"
	"testing"
	"time"
)

// longWait is a worker that has waited 65 minutes on a task of its own.
func longWait(name string, act time.Time) Row {
	r := row(name, LongWait, act)
	r.Since, r.WaitingAt, r.Wrote = 65*time.Minute, act, act
	return r
}

func TestLongWaitIsAnEventOfItsOwn(t *testing.T) {
	act := t0.Add(-65 * time.Minute)
	f := &fake{snaps: []Snapshot{snap(longWait("a", act), row("b", Working, t0))}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "a waited 65 min on its own task") || strings.Contains(out, "silent") {
		t.Fatalf("out:\n%s", out)
	}
	if len(f.notified) != 1 || f.notified[0] != "a waited 65 min on its own task" {
		t.Fatalf("notified %q", f.notified)
	}
	if got := f.store.marks["s-a"].Waited; got != act.UnixNano() {
		t.Fatalf("marked %d, want %d", got, act.UnixNano())
	}
}

func TestLongWaitIsReportedOnceAcrossRestarts(t *testing.T) {
	act := t0.Add(-65 * time.Minute)
	f := &fake{snaps: []Snapshot{snap(longWait("a", act))}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	// A restarted watch lists it as reported and says nothing more of it.
	again(f, snap(longWait("a", act)))
	o := opts()
	o.Timeout = time.Minute
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if strings.Contains(out, "waited 65 min") || !strings.Contains(out, "long-wait (reported)") || !strings.Contains(out, "timeout after 1m0s") || len(f.notified) != 0 {
		t.Fatalf("out:\n%s\nnotified %q", out, f.notified)
	}
}

func TestWaitingWorkerPastTheSilentThresholdIsNoEvent(t *testing.T) {
	w := row("a", Waiting, t0.Add(-3*time.Hour))
	w.Since, w.WaitingAt = 3*time.Hour, t0.Add(-3*time.Hour)
	f := &fake{snaps: []Snapshot{snap(w)}}
	o := opts()
	o.Timeout = time.Minute
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "timeout after") || len(f.notified) != 0 || len(f.store.marks) != 0 {
		t.Fatalf("out:\n%s\nnotified %q marks %v", f.out.String(), f.notified, f.store.marks)
	}
}

func TestRunningTurnWithNoWriteIsStillSilent(t *testing.T) {
	f := &fake{snaps: []Snapshot{snap(row("a", Silent, t0.Add(-11*time.Minute)))}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "a silent for 10 min") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}

func TestLongWaitMarkIsSupersededByNewerActivity(t *testing.T) {
	act := t0.Add(-65 * time.Minute)
	m := Marks{"s-a": {Waited: act.UnixNano()}}
	same := longWait("a", act)
	if m.supersede(same, t0) || m["s-a"].Waited == 0 {
		t.Fatal("the same wait stays marked")
	}
	woke := row("a", Waiting, t0.Add(-time.Minute))
	if !m.supersede(woke, t0) || len(m) != 0 {
		t.Fatalf("newer activity ends the mark: %v", m)
	}
}

func TestLongWaitWorkerIsWaitedForAndCheckedIn(t *testing.T) {
	act := t0.Add(-65 * time.Minute)
	f := &fake{store: memStore{marks: Marks{"s-a": {Waited: act.UnixNano()}}}, snaps: []Snapshot{snap(longWait("a", act))}}
	if err := run(t, f, checkinOpts(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "check-in after 15m") || !strings.Contains(out, "long-wait 1h (reported)") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestLongWaitLineIsSafe(t *testing.T) {
	r := longWait("a\x1b[31m\nb", t0.Add(-65*time.Minute))
	got := (&watcher{}).line(r)
	if strings.ContainsAny(got, "\x1b\n") {
		t.Fatalf("%q", got)
	}
}

// stoppedFor is a reported stop that stays reported, d ago.
func stoppedFor(name string, d time.Duration) (Row, Marks) {
	r := row(name, Stopped, t0.Add(-d))
	r.Since = d
	return r, Marks{r.SessionID: {Stop: r.StopAt.UnixNano()}}
}

func reminderOpts() Options {
	o := opts()
	o.DoneReminder = 30 * time.Minute
	return o
}

func TestReminderWithAnEvent(t *testing.T) {
	a, marks := stoppedFor("a", 45*time.Minute)
	f := &fake{store: memStore{marks: marks}, snaps: []Snapshot{snap(a, row("b", Stopped, t0))}}
	if err := run(t, f, reminderOpts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	want := "qm watch: a stopped 45m ago and is still open: `qm up done a` closes it once its work is accepted (`qm finish a` once its pull request is merged)"
	if !strings.Contains(out, want) || strings.Count(out, "still open") != 1 {
		t.Fatalf("out:\n%s", out)
	}
	// It is no event: the notifier hears of b only, and the marks of a stay.
	if len(f.notified) != 1 || f.notified[0] != "b stopped" || f.store.marks["s-a"] != marks["s-a"] {
		t.Fatalf("notified %q marks %v", f.notified, f.store.marks)
	}
}

func TestReminderInACheckin(t *testing.T) {
	a, marks := stoppedFor("a", 45*time.Minute)
	o := reminderOpts()
	o.Checkin = 15 * time.Minute
	f := &fake{store: memStore{marks: marks}, snaps: []Snapshot{snap(a, row("b", Working, t0))}}
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	out := afterTable(f.out.String())
	if !strings.Contains(out, "check-in after 15m") || !strings.Contains(out, "`qm up done a`") {
		t.Fatalf("out:\n%s", out)
	}
	if len(f.notified) != 0 || f.store.marks["s-a"] != marks["s-a"] {
		t.Fatalf("a reminder marks and wakes nothing: %q %v", f.notified, f.store.marks)
	}
}

func TestReminderWhenNoWorkerIsLeft(t *testing.T) {
	a, marks := stoppedFor("a", 45*time.Minute)
	f := &fake{store: memStore{marks: marks}, snaps: []Snapshot{snap(a)}}
	if err := run(t, f, reminderOpts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	i, j := strings.Index(out, "`qm up done a`"), strings.Index(out, "no worker to wait for")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("out:\n%s", out)
	}
	again(f, snap(a))
	f.now = t0.Add(time.Minute)
	if err := run(t, f, reminderOpts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "`qm up done a`") || !strings.Contains(f.out.String(), "no worker") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}

func TestReminderNeedsTheThresholdAReportAndAStop(t *testing.T) {
	for _, tc := range []struct {
		name   string
		row    func() (Row, Marks)
		remind time.Duration
		want   bool
	}{
		{"past the threshold", func() (Row, Marks) { return stoppedFor("a", 31*time.Minute) }, 30 * time.Minute, true},
		{"at the threshold", func() (Row, Marks) { return stoppedFor("a", 30*time.Minute) }, 30 * time.Minute, false},
		{"before the threshold", func() (Row, Marks) { return stoppedFor("a", 10*time.Minute) }, 30 * time.Minute, false},
		{"zero is never", func() (Row, Marks) { return stoppedFor("a", 9*time.Hour) }, 0, false},
		{"a stop not yet reported is an event, not a reminder", func() (Row, Marks) {
			r, _ := stoppedFor("a", 45*time.Minute)
			return r, nil
		}, 30 * time.Minute, false},
		{"a worker that started again is not named", func() (Row, Marks) {
			r, m := stoppedFor("a", 45*time.Minute)
			r.State = Working
			return r, m
		}, 30 * time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, marks := tc.row()
			o := opts()
			o.DoneReminder = tc.remind
			o.Timeout = time.Minute
			f := &fake{store: memStore{marks: marks}, snaps: []Snapshot{snap(r, row("b", Working, t0))}}
			// b stops at the second check, so the watch prints something.
			f.snaps = append(f.snaps, snap(r, row("b", Stopped, t0)))
			if err := run(t, f, o); err != nil {
				t.Fatal(err)
			}
			got := strings.Contains(f.out.String(), "`qm up done a`")
			if got != tc.want {
				t.Fatalf("reminder printed %v, want %v; out:\n%s", got, tc.want, f.out.String())
			}
		})
	}
}

func TestReminderNameIsSafe(t *testing.T) {
	a, marks := stoppedFor("a\x1b[31m\nb", 45*time.Minute)
	f := &fake{store: memStore{marks: marks}, snaps: []Snapshot{snap(a)}}
	if err := run(t, f, reminderOpts()); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(f.out.String(), "\x1b") || strings.Contains(f.out.String(), "\nb") {
		t.Fatalf("%q", f.out.String())
	}
}

// A second wait that starts after a write the transcript's mtime does not show
// (a missing transcript) is a wait of its own, not the first one again.
func TestSecondLongWaitWithTheSameActivityIsReported(t *testing.T) {
	act := t0.Add(-3 * time.Hour)
	first := longWait("a", act)
	first.WaitingAt = t0.Add(-2 * time.Hour)
	second := longWait("a", act)
	second.WaitingAt = t0.Add(-70 * time.Minute)
	f := &fake{snaps: []Snapshot{snap(first)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	again(f, snap(second))
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "a waited 65 min on its own task") || len(f.notified) != 1 {
		t.Fatalf("out:\n%s\nnotified %q", f.out.String(), f.notified)
	}
}

func TestOlderLongWaitClaimNeverReplacesANewerMark(t *testing.T) {
	newer := longWait("a", t0.Add(-30*time.Minute))
	older := longWait("a", t0.Add(-65*time.Minute))
	m := Marks{"s-a": {Waited: newer.waitFrom().UnixNano()}}
	if !m.reported(older) {
		t.Fatal("an older wait counts as reported when a newer one is marked")
	}
}

func TestReminderNamesOnlyAUsableUniqueName(t *testing.T) {
	for name, names := range map[string][]string{
		"shell characters": {"a;rm -rf x"},
		"a space":          {"a b"},
		"a shared name":    {"a", "a"},
	} {
		t.Run(name, func(t *testing.T) {
			var rows []Row
			marks := Marks{}
			for i, n := range names {
				r, _ := stoppedFor(n, 45*time.Minute)
				r.SessionID += string(rune('0' + i))
				marks[r.SessionID] = Mark{Stop: r.StopAt.UnixNano()}
				rows = append(rows, r)
			}
			f := &fake{store: memStore{marks: marks}, snaps: []Snapshot{snap(rows...)}}
			if err := run(t, f, reminderOpts()); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(f.out.String(), "qm up done") {
				t.Fatalf("out:\n%s", f.out.String())
			}
		})
	}
}
