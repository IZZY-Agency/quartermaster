package main

import (
	"io"
	"os"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

// stopExit ends qm; a test ends the command's goroutine instead.
var stopExit = os.Exit

// stopOnSilentTmux makes a tmux or ps run of the tmux launcher that was ended
// at launch.CallDeadline stop the command named command: one line on stderr and
// exit status 1, at that point. The returned func takes it back. It is for the
// commands that open, close or record windows (spawn worker, up, down,
// finish); every other command, and every hook, gets the error.
//
// Why stop, and not return the error: what calls the launcher reads an error as
// "not there" and goes on (a second window for a session that has one, a record
// forgotten). Before the bound these commands waited for ever, and the way out
// was Ctrl-C. None of them handles an interrupt while a tmux call runs (their
// one handler holds signals while an agterm tab's tint changes, and no tmux
// runs then), so an interrupt there ended qm at once: no more calls, no more
// writes, no deferred call run, its locks freed by the system. os.Exit does the
// same. Stopping here leaves what Ctrl-C on the hang left, and no more; that is
// the whole safety argument, and it holds only while it stays true.
//
// A call with a deadline of its caller's own is not stopped here: it returns
// its error.
func stopOnSilentTmux(command string, stderr io.Writer) (restore func()) {
	old := launch.OnSilentTmux
	launch.OnSilentTmux = func(err error) {
		printLine(stderr, "%s: %v; qm stopped here: a window it was opening or closing in that call may or may not have opened or closed, and nothing after it was done. When it answers again, look at the windows tmux shows (tmux list-windows -a) before you run qm again: a window that did open runs its session.", command, err)
		stopExit(1)
	}
	return func() { launch.OnSilentTmux = old }
}
