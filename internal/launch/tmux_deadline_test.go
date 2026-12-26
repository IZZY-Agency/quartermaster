package launch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// tmuxFake is a tmux (and ps) that answers only what answers names, by
// command, and takes every other call without answering: such a run ends when
// its context does, and says what Exec says of a killed command, not the
// context's error. calls are the commands it got.
type tmuxFake struct {
	answers map[string]func() ([]byte, error)
	calls   []string
	// before changes what the fake owns for a command it then does not answer.
	before map[string]func()
}

func (f *tmuxFake) run(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd := bin
	if bin == "tmux" {
		if args[0] == "-u" {
			args = args[1:]
		}
		cmd = args[0]
	}
	f.calls = append(f.calls, cmd)
	if answer, ok := f.answers[cmd]; ok {
		return answer()
	}
	if change, ok := f.before[cmd]; ok {
		change()
	}
	<-ctx.Done()
	return nil, errors.New("signal: killed")
}

func says(out string) func() ([]byte, error) {
	return func() ([]byte, error) { return []byte(out), nil }
}

func fails(msg string) func() ([]byte, error) {
	return func() ([]byte, error) { return nil, errors.New(msg) }
}

// listedShell is list-windows' line of window @1 of session $1, one pane that
// runs a shell.
var listedShell = strings.Join([]string{"@1", "$1", "1", "0", "0", "100", "/dev/ttys001", "zsh", "n"}, sep) + "\n"

var spec = LaunchSpec{Name: "n", Cwd: "/w", Script: "/s", WorkspaceName: "proj"}

// stops sets OnSilentTmux for the test and returns what it was called with.
func stops(t *testing.T) *[]error {
	t.Helper()
	got := new([]error)
	old := OnSilentTmux
	OnSilentTmux = func(err error) { *got = append(*got, err) }
	t.Cleanup(func() { OnSilentTmux = old })
	return got
}

// timedOut fails unless err says once that who did not answer and keeps the
// timeout as its cause.
func timedOut(t *testing.T, err error, who string) {
	t.Helper()
	want := who + " did not answer in 0.02 s"
	if err == nil || strings.Count(err.Error(), want) != 1 {
		t.Fatalf("err = %v, want %q once", err, want)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v does not keep context.DeadlineExceeded", err)
	}
	if strings.Contains(err.Error(), "tmux: tmux") {
		t.Errorf("err = %v names tmux twice", err)
	}
}

func TestACallTmuxDoesNotAnswerEnds(t *testing.T) {
	shortCalls(t, 20*time.Millisecond)
	ctx := context.Background()
	ref := SessionRef{Launcher: "tmux", ID: "@1", Name: "n", Workspace: "proj"}
	window := func(tm Tmux, s LaunchSpec) error { _, err := tm.Spawn(ctx, s); return err }
	bare := LaunchSpec{Name: "n", Cwd: "/w", Script: "/s"}
	for name, c := range map[string]struct {
		answers map[string]func() ([]byte, error)
		inside  bool
		do      func(Tmux) error
		who     string // "" is tmux
		last    string // the command that was not answered
	}{
		"has-session": {do: func(tm Tmux) error { return window(tm, spec) }, last: "has-session"},
		"new-window":  {inside: true, do: func(tm Tmux) error { return window(tm, bare) }, last: "new-window"},
		"new-session": {do: func(tm Tmux) error { return window(tm, bare) }, last: "new-session"},
		"sessions":    {do: func(tm Tmux) error { _, err := tm.Sessions(ctx, "proj"); return err }, last: "list-windows"},
		"locate":      {do: func(tm Tmux) error { _, err := tm.Locate(ctx, ref); return err }, last: "list-windows"},
		"close":       {do: func(tm Tmux) error { return tm.Close(ctx, ref) }, last: "list-windows"},
		"rename":      {do: func(tm Tmux) error { return tm.RenameWindow(ctx, "@1", "n") }, last: "rename-window"},
		"pane of":     {do: func(tm Tmux) error { _, _, _, err := tm.PaneOf(ctx, "%1"); return err }, last: "display-message"},
		"window of":   {do: func(tm Tmux) error { _, err := tm.WindowOf(ctx, "%1"); return err }, last: "display-message"},
		"panes":       {do: func(tm Tmux) error { _, err := tm.WindowPanes(ctx, "@1"); return err }, last: "list-panes"},
		"tty":         {do: func(tm Tmux) error { _, err := tm.PaneTTY(ctx, "@1"); return err }, last: "list-panes"},
		"processes": {
			answers: map[string]func() ([]byte, error){"list-windows": says(listedShell)},
			do:      func(tm Tmux) error { _, err := tm.Sessions(ctx, "proj"); return err },
			who:     "ps", last: "ps",
		},
	} {
		t.Run(name, func(t *testing.T) {
			stopped := stops(t)
			f := &tmuxFake{answers: c.answers}
			tm := Tmux{Bin: "tmux", Run: f.run, Inside: c.inside}
			err := within(t, func() error { return c.do(tm) })
			who := c.who
			if who == "" {
				who = "tmux"
			}
			timedOut(t, err, who)
			if len(*stopped) != 1 {
				t.Fatalf("OnSilentTmux got %v, want one call", *stopped)
			}
			timedOut(t, (*stopped)[0], who)
			if errors.Is(err, ErrGone) {
				t.Errorf("err = %v reads as gone", err)
			}
			if got := f.calls[len(f.calls)-1]; got != c.last {
				t.Errorf("calls %q, want the last to be %s", f.calls, c.last)
			}
		})
	}
}

// A has-session that is not answered, or fails otherwise, does not say that
// the session is missing.
func TestASessionNotCheckedIsNotCreated(t *testing.T) {
	shortCalls(t, 20*time.Millisecond)
	for name, answers := range map[string]map[string]func() ([]byte, error){
		"silent":  nil,
		"refused": {"has-session": fails("error connecting to /tmp/tmux-1/default (Permission denied)")},
	} {
		t.Run(name, func(t *testing.T) {
			f := &tmuxFake{answers: answers}
			err := within(t, func() error {
				_, err := (Tmux{Bin: "tmux", Run: f.run}).Spawn(context.Background(), spec)
				return err
			})
			if err == nil || errors.Is(err, ErrMaybeStarted) {
				t.Errorf("err = %v, want an error that started nothing", err)
			}
			if !slices.Equal(f.calls, []string{"has-session"}) {
				t.Errorf("calls %q, want has-session alone", f.calls)
			}
		})
	}
}

// exited is a failure of a command that ended with an exit status, as Exec
// returns one.
type exited struct {
	msg  string
	code int
}

func (e exited) Error() string {
	return "tmux: " + e.msg + ": " + e.Unwrap().Error()
}

func (e exited) Unwrap() error { return exitStatus(e.code) }

type exitStatus int

func (c exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(c)) }

func (c exitStatus) ExitCode() int { return int(c) }

// Only tmux's own "no such session" answers, with exit status 1, create the
// session.
func TestAMissingSessionIsCreated(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		created bool
	}{
		{"no session", exited{"can't find session: proj", 1}, true},
		// A server that runs with no session at all (exit-empty off).
		{"empty server", exited{"no current target", 1}, true},
		{"no server", exited{"no server running on /tmp/tmux-1/default", 1}, true},
		{"no socket", exited{"error connecting to /tmp/tmux-1/default (No such file or directory)", 1}, true},
		{"no exit status", errors.New("can't find session: proj"), true},
		{"another exit status", exited{"can't find session: proj", 2}, false},
		{"refused", exited{"error connecting to /tmp/tmux-1/default (Permission denied)", 1}, false},
		{"words in the path", exited{"error connecting to /dev/null/no current target (Not a directory)", 1}, false},
		{"session words in the path", exited{"error connecting to /dev/null/can't find session: x (Not a directory)", 1}, false},
		{"server words in the path", exited{"error connecting to /dev/null/no server running on x (Not a directory)", 1}, false},
		{"missing window", exited{"can't find window: proj", 1}, false},
		{"missing pane", exited{"can't find pane: %1", 1}, false},
		{"more than no target", exited{"no current target: proj", 1}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &tmuxFake{answers: map[string]func() ([]byte, error){
				"has-session": func() ([]byte, error) { return nil, c.err },
				"new-session": says("@1\n"),
			}}
			ref, err := (Tmux{Bin: "tmux", Run: f.run}).Spawn(context.Background(), spec)
			if c.created && (err != nil || ref.ID != "@1") {
				t.Fatalf("ref %v, err %v, want the session created", ref, err)
			}
			if !c.created && (err == nil || !slices.Equal(f.calls, []string{"has-session"})) {
				t.Errorf("err %v, calls %q, want has-session alone", err, f.calls)
			}
		})
	}
}

// What a command that changes something did before its time ran out is not
// known: the window is open, or gone, and the error says neither. Nothing is
// run after it.
func TestATmuxCallThatTimedOutMayHaveWorked(t *testing.T) {
	shortCalls(t, 20*time.Millisecond)
	ctx := context.Background()
	t.Run("new-window", func(t *testing.T) {
		stopped := stops(t)
		windows := []string{}
		f := &tmuxFake{answers: map[string]func() ([]byte, error){"has-session": says("")}}
		f.before = map[string]func(){"new-window": func() { windows = append(windows, "n") }}
		err := within(t, func() error {
			_, err := (Tmux{Bin: "tmux", Run: f.run}).Spawn(ctx, spec)
			return err
		})
		timedOut(t, err, "tmux")
		if !errors.Is(err, ErrMaybeStarted) {
			t.Errorf("err = %v, want ErrMaybeStarted", err)
		}
		if !slices.Equal(windows, []string{"n"}) {
			t.Errorf("windows %q, want the one tmux opened", windows)
		}
		if !slices.Equal(f.calls, []string{"has-session", "new-window"}) || len(*stopped) != 1 {
			t.Errorf("calls %q, stops %v", f.calls, *stopped)
		}
	})
	t.Run("new-session", func(t *testing.T) {
		f := &tmuxFake{answers: map[string]func() ([]byte, error){"has-session": fails("can't find session: proj")}}
		err := within(t, func() error {
			_, err := (Tmux{Bin: "tmux", Run: f.run}).Spawn(ctx, spec)
			return err
		})
		if !errors.Is(err, ErrMaybeStarted) {
			t.Errorf("err = %v, want ErrMaybeStarted", err)
		}
	})
	t.Run("kill-window", func(t *testing.T) {
		stopped := stops(t)
		windows := []string{"@1"}
		f := &tmuxFake{answers: map[string]func() ([]byte, error){"list-windows": says(listedShell), "ps": says("")}}
		f.before = map[string]func(){"if-shell": func() { windows = nil }}
		err := within(t, func() error {
			return (Tmux{Bin: "tmux", Run: f.run}).Close(ctx, SessionRef{Launcher: "tmux", ID: "@1", Name: "n", Workspace: "proj"})
		})
		timedOut(t, err, "tmux")
		if errors.Is(err, ErrGone) || errors.As(err, new(*ChangedError)) {
			t.Errorf("err = %v, want neither gone nor changed", err)
		}
		if len(windows) != 0 {
			t.Errorf("windows %q, want the one tmux closed gone", windows)
		}
		if !slices.Equal(f.calls, []string{"list-windows", "if-shell"}) || len(*stopped) != 1 {
			t.Errorf("calls %q, stops %v", f.calls, *stopped)
		}
	})
}

func TestATmuxCallKeepsItsContextsDeadline(t *testing.T) {
	shortCalls(t, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	want, _ := ctx.Deadline()
	stopped := stops(t)
	f := &tmuxFake{}
	var got time.Time
	tm := Tmux{Bin: "tmux", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		got, _ = ctx.Deadline()
		return f.run(ctx, bin, args...)
	}}
	err := within(t, func() error { return tm.RenameWindow(ctx, "@1", "n") })
	if !got.Equal(want) {
		t.Errorf("deadline %v, want the caller's %v", got, want)
	}
	// Ended by the caller's own deadline, not said to be tmux's silence.
	if err == nil || strings.Contains(err.Error(), "did not answer") {
		t.Errorf("err = %v", err)
	}
	if len(*stopped) != 0 {
		t.Errorf("OnSilentTmux got %v for a caller's own deadline", *stopped)
	}
}
