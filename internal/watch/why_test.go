package watch

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Each way a watch ends without an error has its reason (#151).
func TestRunWhy(t *testing.T) {
	cases := []struct {
		name string
		f    *fake
		o    Options
		want string
	}{
		{"event", &fake{snaps: []Snapshot{snap(row("a", Working, t0)), snap(row("a", Stopped, t0))}}, opts(), WhyEvent},
		{"nothing", &fake{snaps: []Snapshot{snap(row("a", Gone, t0))}, store: memStore{marks: Marks{"s-a": {Gone: "s-a"}}}}, opts(), WhyNothing},
		{"timeout", &fake{snaps: []Snapshot{snap(row("a", Working, t0))}}, Options{Interval: 15 * time.Second, Timeout: time.Minute}, WhyTimeout},
		{"check-in", &fake{snaps: []Snapshot{snap(row("a", Working, t0))}}, Options{Interval: 15 * time.Second, Checkin: time.Minute}, WhyCheckin},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.f.now = t0
			why, err := RunWhy(context.Background(), c.o, c.f.deps())
			if err != nil || why != c.want {
				t.Fatalf("why %q, err %v; out:\n%s", why, err, c.f.out.String())
			}
		})
	}
}

func TestRunWhyInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &fake{snaps: []Snapshot{snap(row("a", Working, t0))}, now: t0}
	d := f.deps()
	d.Sleep = func(context.Context, time.Duration) error { cancel(); return context.Canceled }
	why, err := RunWhy(ctx, opts(), d)
	if !errors.Is(err, context.Canceled) || why != "" {
		t.Fatalf("why %q, err %v", why, err)
	}
}
