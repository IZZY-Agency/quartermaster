package main

import (
	"bytes"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
)

const noConfirm = `{"up":{"confirm":false}}`

// unread fails the test if the answer to a question is read.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the answer was read")
	return 0, io.EOF
}

func TestUpConfirmOff(t *testing.T) {
	m := newUpMachine(t)
	m.project(t)
	writeConfig(t, noConfirm)
	swap(t, &upTerminal, func() bool { return true })
	swap(t, &upForeground, func() bool { return true })
	swap[io.Reader](t, &upStdin, unread{t})
	code, out, errs := runQM("up")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	for _, s := range []string{"proj-coord", notAsked, "resumed proj-coord (agterm s-1)"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "[y/N]") {
		t.Errorf("asked:\n%s", out)
	}
}

func TestDownConfirmOff(t *testing.T) {
	m := downWithTwoSessions(t)
	writeConfig(t, noConfirm)
	swap(t, &upTerminal, func() bool { return true })
	swap(t, &upForeground, func() bool { return true })
	swap[io.Reader](t, &upStdin, unread{t})
	code, out, errs := runQM("down")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	if !strings.Contains(out, notAsked) || strings.Contains(out, "[y/N]") {
		t.Errorf("output %q", out)
	}
	if !slices.ContainsFunc(m.term.calls, func(c string) bool {
		return strings.HasPrefix(c, "session close") && strings.Contains(c, "t-c")
	}) {
		t.Errorf("no close call: %v", m.term.calls)
	}
	if after := loadProject(t, m.root); after.DownAt.IsZero() || len(after.Sessions) != 0 {
		t.Errorf("state %+v", after)
	}
}

// A background job has the terminal as its stdin and cannot read it: the
// question is asked all the same, and with no answer nothing happens.
func TestConfirmOffInTheBackgroundAsks(t *testing.T) {
	for _, cmd := range []string{"up", "down"} {
		var m *upMachine
		if cmd == "up" {
			m = newUpMachine(t)
			m.project(t)
		} else {
			m = downWithTwoSessions(t)
		}
		writeConfig(t, noConfirm)
		swap(t, &upTerminal, func() bool { return true })
		swap(t, &upForeground, func() bool { return false })
		swap(t, &upStdin, io.Reader(iotest.ErrReader(syscall.EIO)))
		code, out, errs := runQM(cmd)
		if code != 0 || !strings.Contains(out, "[y/N] nothing ") || strings.Contains(out, notAsked) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", cmd, code, out, errs)
		}
		if len(m.term.acted()) != 0 || !loadProject(t, m.root).DownAt.IsZero() {
			t.Errorf("%s: acted without an answer: %v", cmd, m.term.calls)
		}
	}
}

func TestForegroundNeedsATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = r.Close(), w.Close() }()
	if isForeground(r.Fd()) {
		t.Error("a pipe is no terminal with qm in its foreground")
	}
}

// Without a terminal the setting changes nothing: a coordinator session's
// plain qm down stays refused.
func TestConfirmOffNoTerminalRefuses(t *testing.T) {
	for _, cmd := range []string{"up", "down"} {
		var m *upMachine
		if cmd == "up" {
			m = newUpMachine(t)
			m.project(t)
		} else {
			m = downWithTwoSessions(t)
		}
		writeConfig(t, noConfirm)
		swap(t, &upTerminal, func() bool { return false })
		swap[io.Reader](t, &upStdin, unread{t})
		code, out, errs := runQM(cmd)
		if code != 1 || !strings.Contains(errs, "--yes") || strings.Contains(out, notAsked) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", cmd, code, out, errs)
		}
		if len(m.term.acted()) != 0 || !loadProject(t, m.root).DownAt.IsZero() {
			t.Errorf("%s: acted without an answer: %v", cmd, m.term.calls)
		}
	}
}

func TestConfirmTrueAsks(t *testing.T) {
	for _, cmd := range []string{"up", "down"} {
		if cmd == "up" {
			newUpMachine(t).project(t)
		} else {
			downWithTwoSessions(t)
		}
		writeConfig(t, `{"up":{"confirm":true}}`)
		swap(t, &upTerminal, func() bool { return true })
		swap(t, &upStdin, io.Reader(strings.NewReader("n\n")))
		code, out, errs := runQM(cmd)
		if code != 0 || !strings.Contains(out, "[y/N] nothing ") || strings.Contains(out, notAsked) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", cmd, code, out, errs)
		}
	}
}

func TestConfirmOffWithFlagsSaysNothing(t *testing.T) {
	for _, args := range [][]string{
		{"up", "--yes"}, {"up", "--dry-run"}, {"down", "--yes"}, {"down", "--keep-open"},
	} {
		if args[0] == "up" {
			newUpMachine(t).project(t)
		} else {
			downWithTwoSessions(t)
		}
		writeConfig(t, noConfirm)
		swap(t, &upTerminal, func() bool { return true })
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 0 || strings.Contains(out.String(), notAsked) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out.String(), errb.String())
		}
	}
}

func TestUpAdoptAsksWithConfirmOff(t *testing.T) {
	m := newAdoptMachine(t)
	writeConfig(t, noConfirm)
	swap(t, &upTerminal, func() bool { return true })
	swap(t, &upStdin, io.Reader(strings.NewReader("1\n2\nn\n")))
	code, out, errs := runQM("up")
	if code != 0 || !strings.Contains(out, "Proceed? [y/N]") || !strings.Contains(out, "nothing adopted") || strings.Contains(out, notAsked) {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	if _, ok := stateOf(t, m.root); ok {
		t.Errorf("adopted without a yes")
	}
}

// qm up --adopt on a project already held asks only for the workers.
func TestUpAdoptLaterAsksWithConfirmOff(t *testing.T) {
	m := newLaterMachine(t)
	writeConfig(t, noConfirm)
	swap(t, &upTerminal, func() bool { return true })
	swap(t, &upStdin, io.Reader(strings.NewReader("a\nn\n")))
	code, out, errs := runQM("up", "--adopt")
	if code != 0 || !strings.Contains(out, "Proceed? [y/N]") || !strings.Contains(out, "nothing adopted") || strings.Contains(out, notAsked) {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	if p := loadProject(t, m.root); len(p.Adopted) != 0 {
		t.Errorf("adopted without a yes: %+v", p.Adopted)
	}
}
