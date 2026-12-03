package watch

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

// Only the rows of quiet workers qm started, known and not gone, in agterm,
// are cleared: attended ones, hand-started ones, gone ones and tmux panes
// are not; a choice the Record lacks follows WorkersQuiet.
func TestWatchSeenClearsQuietWorkersOnly(t *testing.T) {
	yes, no := true, false
	spawned := func(name string, st State, attended *bool) Row {
		r := tab(name, st, t0)
		r.Spawned, r.Attended = true, attended
		return r
	}
	tmux := spawned("tmux", Working, &no)
	tmux.Tab = launch.SessionRef{Launcher: "tmux", ID: "@1"}
	rows := []Row{
		spawned("quiet", Working, &no),
		spawned("stopped", Stopped, &no),
		spawned("attended", Working, &yes),
		spawned("old", Working, nil),
		spawned("gone", Gone, &no),
		spawned("unknown", Unknown, &no),
		tab("hand", Working, t0),
		tmux,
	}
	for _, tc := range []struct {
		quietDefault bool
		want         []string
	}{
		{true, []string{"t-quiet", "t-stopped", "t-old"}},
		{false, []string{"t-quiet", "t-stopped"}},
	} {
		var got []string
		o := opts()
		o.WorkersQuiet = tc.quietDefault
		w := &watcher{o: o, d: Deps{Now: time.Now, Seen: func(_ context.Context, rows []Row) {
			for _, r := range rows {
				got = append(got, r.Tab.ID)
			}
		}}}
		w.seen(context.Background(), rows, time.Now())
		if !slices.Equal(got, tc.want) {
			t.Errorf("default quiet %v: cleared %q, want %q", tc.quietDefault, got, tc.want)
		}
	}
}

// A slow agterm holds a look for seenTimeout at most.
func TestWatchSeenIsBounded(t *testing.T) {
	no := false
	var rows []Row
	for _, n := range []string{"a", "b", "c"} {
		r := tab(n, Working, t0)
		r.Spawned, r.Attended = true, &no
		rows = append(rows, r)
	}
	calls := 0
	w := &watcher{o: opts(), d: Deps{Now: time.Now, Seen: func(ctx context.Context, _ []Row) {
		calls++
		<-ctx.Done()
	}}}
	began := time.Now()
	w.seen(context.Background(), rows, began)
	if took := time.Since(began); took > seenTimeout+500*time.Millisecond || calls != 1 {
		t.Errorf("took %v over %d calls, want one call within %v", took, calls, seenTimeout)
	}
}

// The clear never outlasts the watch's own timeout.
func TestWatchSeenEndsWithTheWatch(t *testing.T) {
	no := false
	r := tab("a", Working, t0)
	r.Spawned, r.Attended = true, &no
	o := opts()
	o.Timeout = 100 * time.Millisecond
	w := &watcher{o: o, d: Deps{Now: time.Now, Seen: func(ctx context.Context, _ []Row) { <-ctx.Done() }}}
	began := time.Now()
	w.seen(context.Background(), []Row{r}, began)
	if took := time.Since(began); took > 600*time.Millisecond {
		t.Errorf("took %v, want the watch's 100ms", took)
	}
}
