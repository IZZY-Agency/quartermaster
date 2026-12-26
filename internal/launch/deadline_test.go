package launch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// shortCalls shortens the default deadline of an agtermctl call.
func shortCalls(t *testing.T, d time.Duration) {
	t.Helper()
	old := CallDeadline
	t.Cleanup(func() { CallDeadline = old })
	CallDeadline = d
}

// silent is an agterm that takes every call and answers none: a run ends only
// when its context does.
func silent(ctx context.Context, _ string, _ ...string) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// within runs do and fails when it has not returned after a time far past the
// shortened deadline.
func within(t *testing.T, do func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- do() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not return")
		return nil
	}
}

func TestACallAgtermDoesNotAnswerEnds(t *testing.T) {
	shortCalls(t, 20*time.Millisecond)
	a := Agterm{Bin: "agtermctl", Run: silent}
	ctx := context.Background()
	ref := SessionRef{Launcher: "agterm", ID: "S1"}
	for name, do := range map[string]func() error{
		"session new":  func() error { _, err := a.Spawn(ctx, LaunchSpec{Name: "n", Cwd: "/w", Script: "/s"}); return err },
		"session type": func() error { _, err := a.Reuse(ctx, ref, "/s"); return err },
		"close":        func() error { return a.Close(ctx, ref) },
		"restore":      func() error { return a.Pin(ctx, "S1") },
		"rename":       func() error { return a.Rename(ctx, "S1", "n") },
		"tree":         func() error { _, err := a.Sessions(ctx, ""); return err },
	} {
		t.Run(name, func(t *testing.T) {
			err := within(t, do)
			if err == nil || strings.Count(err.Error(), "agterm did not answer in 0.02 s") != 1 {
				t.Fatalf("err = %v", err)
			}
		})
	}
	t.Run("events", func(t *testing.T) {
		if err := within(t, func() error {
			if a.KnowsEvent(ctx, "session.created") {
				return errors.New("a silent agterm knows no event")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

// What a call that changes something did before its time ran out is not known,
// so it is never taken for one that did nothing.
func TestACallThatTimedOutMayHaveWorked(t *testing.T) {
	shortCalls(t, 20*time.Millisecond)
	a := Agterm{Bin: "agtermctl", Run: silent}
	ctx := context.Background()
	_, err := a.Spawn(ctx, LaunchSpec{Name: "n", Cwd: "/w", Script: "/s"})
	if !errors.Is(err, ErrMaybeStarted) || !errors.Is(err, ErrNoAnswer) {
		t.Errorf("session new: %v", err)
	}
	_, err = a.Reuse(ctx, SessionRef{ID: "S1"}, "/s")
	if errors.Is(err, ErrRefused) || !errors.Is(err, ErrNoAnswer) {
		t.Errorf("session type: %v", err)
	}
	if err = a.Close(ctx, SessionRef{ID: "S1"}); errors.Is(err, ErrGone) || !errors.Is(err, ErrNoAnswer) {
		t.Errorf("session close: %v", err)
	}
	if err = a.setTint(ctx, "S1", Tint{}); unapplied(err) {
		t.Errorf("session tint taken as not applied: %v", err)
	}
}

// A change that agterm makes and then does not answer is reported once, as
// not known, and not asked for again.
func TestPerformedThenSilent(t *testing.T) {
	shortCalls(t, 20*time.Millisecond)
	for name, c := range map[string]struct {
		do      func(Agterm) error
		unknown func(error) bool
	}{
		"session tint": {
			func(a Agterm) error { return a.setTint(context.Background(), "S1", Tint{Color: "#102030", On: "tab"}) },
			func(err error) bool { return !unapplied(err) },
		},
		"session rename": {
			func(a Agterm) error { return a.Rename(context.Background(), "S1", "n") },
			func(err error) bool { return !errors.Is(err, ErrGone) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			var done []string
			a := Agterm{Bin: "agtermctl", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
				done = append(done, strings.Join(args, " "))
				return silent(ctx, bin, args...)
			}}
			err := within(t, func() error { return c.do(a) })
			if !errors.Is(err, ErrNoAnswer) || !c.unknown(err) || len(done) != 1 || !strings.HasPrefix(done[0], name) {
				t.Errorf("err = %v, calls %v", err, done)
			}
		})
	}
}

func TestACallersDeadlineIsKept(t *testing.T) {
	shortCalls(t, 20*time.Millisecond)
	want := time.Now().Add(time.Hour)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	var got time.Time
	a := Agterm{Bin: "agtermctl", Run: func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		got, _ = ctx.Deadline()
		return []byte(`{"ok":true}`), nil
	}}
	if err := a.Pin(ctx, "S1"); err != nil {
		t.Fatal(err)
	}
	if !got.Equal(want) {
		t.Errorf("deadline = %v, want the caller's %v", got, want)
	}
}

// A caller's own deadline that ran out is not reported as the default one.
func TestACallersDeadlineIsNotTheDefaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err := Agterm{Bin: "agtermctl", Run: silent}.Pin(ctx, "S1")
	if errors.Is(err, ErrNoAnswer) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
}

// The real runner ends a command that does not answer.
func TestExecEndsASilentAgtermctl(t *testing.T) {
	shortCalls(t, 100*time.Millisecond)
	bin := filepath.Join(t.TempDir(), "agtermctl")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := Agterm{Bin: bin, Run: Exec}
	err := within(t, func() error {
		_, err := a.Spawn(context.Background(), LaunchSpec{Name: "n", Cwd: "/w", Script: "/s"})
		return err
	})
	if !errors.Is(err, ErrNoAnswer) || !errors.Is(err, ErrMaybeStarted) || strings.Contains(err.Error(), "signal:") {
		t.Errorf("err = %v", err)
	}
}
