package watch

import (
	"context"
	"strings"
	"testing"
	"time"
)

// afterTable is the check-in at the end of a watch's output, after the first
// table.
func afterTable(out string) string {
	_, rest, _ := strings.Cut(out, "qm watch: check-in")
	return "qm watch: check-in" + rest
}

func checkinOpts(d time.Duration) Options {
	o := opts()
	o.Checkin = d
	return o
}

func TestCheckinWithAWorkingWorker(t *testing.T) {
	a := row("a", Working, t0)
	a.Started, a.Context = t0.Add(-31*time.Minute), 95_400
	f := &fake{snaps: []Snapshot{snap(a)}, doing: func(r Row) (string, string) { return "Bash", "go test ./..." }}
	if err := run(t, f, checkinOpts(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !f.now.Equal(t0.Add(15 * time.Minute)) {
		t.Fatalf("exited at %v after the start", f.now.Sub(t0))
	}
	out := f.out.String()
	for _, want := range []string{"qm watch: check-in after 15m, not an event", "1 worker unfinished", "a ", "working", "46m", "15m", "95k", "Bash go test ./..."} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if len(f.notified) != 0 {
		t.Fatalf("a check-in is no event, notified %q", f.notified)
	}
}

func TestCheckinSample(t *testing.T) {
	a, b := row("alpha", Working, t0.Add(-8*time.Second)), row("beta", Waiting, t0.Add(-9*time.Minute))
	a.Started, a.Context, a.Wrote = t0.Add(-46*time.Minute), 95_400, a.Activity
	b.Started, b.Context, b.WaitingAt, b.Wrote = t0.Add(-2*time.Hour), 180_000, t0.Add(-12*time.Minute), b.Activity
	got := Checkin([]Row{a, b}, nil, t0, 15*time.Minute, func(r Row) (string, string) {
		if r.Name == "alpha" {
			return "Bash", "go test -run TestWatch ./internal/watch/..."
		}
		return "Read", "state.go"
	})
	want := `qm watch: check-in after 15m, not an event (nothing stopped, went silent, waited too long or went away); 2 workers unfinished
  NAME   STATE        AGE  LAST WRITE  CONTEXT  DOING
  alpha  working      46m  8s          95k      Bash go test -run TestWatch ./internal/…
  beta   waiting 12m  2h   9m          180k     Read state.go
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestCheckinWithOnlyAWaitingWorker(t *testing.T) {
	a := row("a", Waiting, t0)
	a.WaitingAt = t0.Add(-2 * time.Minute)
	f := &fake{snaps: []Snapshot{snap(a)}}
	if err := run(t, f, checkinOpts(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "check-in after 15m") || !strings.Contains(out, "waiting 17m") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestCheckinWithASilentReportedWorker(t *testing.T) {
	act := t0.Add(-11 * time.Minute)
	f := &fake{store: memStore{marks: Marks{"s-a": {Silent: act.UnixNano()}}}, snaps: []Snapshot{snap(row("a", Silent, act))}}
	if err := run(t, f, checkinOpts(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "check-in after 15m") || !strings.Contains(out, "silent (reported)") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestCheckinListsOnlyUnfinishedWorkers(t *testing.T) {
	done := row("done", Stopped, t0)
	f := &fake{store: memStore{marks: Marks{"s-done": {Stop: t0.UnixNano()}}},
		snaps: []Snapshot{snap(done, row("busy", Working, t0))}}
	if err := run(t, f, checkinOpts(time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	out = afterTable(out)
	if strings.Contains(out, "done") || !strings.Contains(out, "busy") || !strings.Contains(out, "1 worker unfinished") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestCheckinChangesNoMark(t *testing.T) {
	act := t0.Add(-11 * time.Minute)
	marks := Marks{"s-a": {Silent: act.UnixNano()}, "s-c": {Stop: t0.UnixNano()}}
	f := &fake{store: memStore{marks: marks.clone()}, snaps: []Snapshot{snap(row("a", Silent, act), row("b", Working, t0), row("c", Stopped, t0))}}
	if err := run(t, f, checkinOpts(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "check-in after") {
		t.Fatalf("no check-in:\n%s", f.out.String())
	}
	if f.store.updates != 0 || len(f.store.marks) != len(marks) || f.store.marks["s-a"] != marks["s-a"] || f.store.marks["s-c"] != marks["s-c"] {
		t.Fatalf("marks changed: %d updates, %v", f.store.updates, f.store.marks)
	}
	if _, ok := f.store.marks["s-b"]; ok || f.tints.updates != 0 || len(f.notified) != 0 {
		t.Fatalf("b marked, or tinted, or notified: %v %d %q", f.store.marks, f.tints.updates, f.notified)
	}
	// Run again: the check-in did not turn anything into (reported).
	again(f, snap(row("a", Silent, act), row("b", Working, t0), row("c", Stopped, t0)))
	if err := run(t, f, checkinOpts(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if out = afterTable(out); strings.Contains(out, "working (reported)") || strings.Count(out, "(reported)") != 1 {
		t.Fatalf("out:\n%s", out)
	}
}

func TestNoCheckin(t *testing.T) {
	stopped := row("a", Stopped, t0.Add(5*time.Minute))
	for name, tc := range map[string]struct {
		o       Options
		snaps   []Snapshot
		marks   Marks
		want    string
		elapsed time.Duration
	}{
		"an event comes first": {checkinOpts(15 * time.Minute), append(workingFor(20, row("a", Working, t0)), snap(stopped)), nil, "a stopped", 5 * time.Minute},
		"zero is none": {func() Options { o := checkinOpts(0); o.Timeout = 30 * time.Minute; return o }(),
			[]Snapshot{snap(row("a", Working, t0))}, nil, "timeout after 30m0s", 30 * time.Minute},
		"the timeout caps it": {func() Options { o := checkinOpts(15 * time.Minute); o.Timeout = 10 * time.Minute; return o }(),
			[]Snapshot{snap(row("a", Working, t0))}, nil, "timeout after 10m0s", 10 * time.Minute},
		"nothing left to wait for": {checkinOpts(time.Minute), []Snapshot{snap(row("a", Stopped, t0))},
			Marks{"s-a": {Stop: t0.UnixNano()}}, "no worker to wait for", 0},
		"nothing left after a while": {checkinOpts(time.Minute), append(workingFor(3, row("a", Working, t0)), snap(row("a", Stopped, t0))),
			Marks{"s-a": {Stop: t0.UnixNano()}}, "no worker left to wait for", 45 * time.Second},
		"only unknown": {checkinOpts(time.Minute), []Snapshot{{Rows: []Row{row("a", Unknown, t0)}, Note: "ps failed"}}, nil, "timeout after 3m0s", 3 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "only unknown" {
				tc.o.Timeout = 3 * time.Minute
			}
			f := &fake{snaps: tc.snaps, store: memStore{marks: tc.marks}}
			if err := run(t, f, tc.o); err != nil {
				t.Fatal(err)
			}
			out := f.out.String()
			if strings.Contains(out, "check-in") || !strings.Contains(out, tc.want) || f.now.Sub(t0) != tc.elapsed && tc.elapsed != 0 {
				t.Fatalf("after %v, out:\n%s", f.now.Sub(t0), out)
			}
		})
	}
}

// workingFor is n snapshots of rows, for the clock to move through before
// the next one.
func workingFor(n int, r Row) []Snapshot {
	out := make([]Snapshot, n)
	for i := range out {
		out[i] = snap(r)
	}
	return out
}

func TestCheckinShorterThanTheInterval(t *testing.T) {
	f := &fake{snaps: []Snapshot{snap(row("a", Working, t0))}}
	if err := run(t, f, checkinOpts(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !f.now.Equal(t0.Add(20*time.Second)) || !strings.Contains(f.out.String(), "check-in after 20s") {
		t.Fatalf("exited after %v, out:\n%s", f.now.Sub(t0), f.out.String())
	}
}

func TestCheckinIsCountedFromTheWatchsStart(t *testing.T) {
	f := &fake{snaps: []Snapshot{snap(row("a", Working, t0))}, now: t0}
	o := checkinOpts(15 * time.Minute)
	o.Start = t0.Add(-10 * time.Minute)
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	if !f.now.Equal(t0.Add(5 * time.Minute)) {
		t.Fatalf("exited after %v", f.now.Sub(t0))
	}
}

func TestCheckinLinesAreSafeAndCut(t *testing.T) {
	a := row("a\x1b]0;x\x07\nb", Working, t0)
	got := Checkin([]Row{a}, nil, t0, time.Minute, func(Row) (string, string) {
		return "Ba\x1bsh", "echo \x1b[2J\r\nhello " + strings.Repeat("é", 100)
	})
	if strings.ContainsAny(got[:len(got)-1], "\x1b\x07\r") || strings.Count(got, "\n") != 3 {
		t.Fatalf("unsafe or extra lines:\n%q", got)
	}
	line := strings.Split(got, "\n")[2]
	if !strings.Contains(line, "Bash echo [2J hello é") || !strings.HasSuffix(line, "…") {
		t.Fatalf("line %q", line)
	}
	_, doing, _ := strings.Cut(line, "Bash")
	doing = "Bash" + doing
	if n := len([]rune(doing)); n != DoingWidth {
		t.Fatalf("the doing text is %d characters, want %d: %q", n, DoingWidth, doing)
	}
}

func TestCheckinWithoutDoing(t *testing.T) {
	got := Checkin([]Row{row("a", Working, t0)}, nil, t0, time.Minute, nil)
	if strings.Contains(got, "  \n") || !strings.Contains(got, "DOING") {
		t.Fatalf("got %q", got)
	}
}

func TestCheckinWriteAgeBlankWithoutATranscript(t *testing.T) {
	// Activity falls back to the spawn time; that is no write.
	a := row("a", Working, t0.Add(-time.Hour))
	a.Started = t0.Add(-time.Hour)
	got := Checkin([]Row{a}, nil, t0, time.Minute, nil)
	line := strings.Split(got, "\n")[2]
	if f := strings.Fields(line); len(f) != 3 || f[2] != "1h" { // name, state, age only
		t.Fatalf("line %q", line)
	}
}

func TestCheckinDueDuringTheFirstSnapshot(t *testing.T) {
	// The first snapshot takes longer than the check-in time: the watch must
	// not sleep a whole interval before it checks in.
	f := &fake{snaps: []Snapshot{snap(row("a", Working, t0))}, now: t0}
	f.snapFn = func(context.Context) error {
		if f.calls == 0 {
			f.now = f.now.Add(2 * time.Second)
		}
		return nil
	}
	o := opts()
	o.Interval, o.Checkin = time.Hour, time.Second
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	if !f.now.Equal(t0.Add(2*time.Second)) || !strings.Contains(f.out.String(), "check-in after 1s") {
		t.Fatalf("exited after %v, out:\n%s", f.now.Sub(t0), f.out.String())
	}
}

func TestCheckinPastTheTimeoutIsATimeout(t *testing.T) {
	// The check-in and the timeout fall on the same check: the timeout caps it.
	f := &fake{snaps: []Snapshot{snap(row("a", Working, t0))}, now: t0}
	f.snapFn = func(context.Context) error {
		if f.calls == 1 {
			f.now = f.now.Add(time.Hour) // a slow second snapshot, past both
		}
		return nil
	}
	o := checkinOpts(time.Minute)
	o.Timeout = 2 * time.Minute
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "check-in") || !strings.Contains(f.out.String(), "timeout after 2m0s") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}
