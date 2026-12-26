package hooks

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
)

// A worker's agterm row shows one line under its name: its tier and the share
// of its compact window in use, "opus/high · 62%". The context-limit hook
// decides when the text has changed enough to show, since it reads the context
// after every tool call anyway, and starts a process of its own for the calls
// to agterm, which it does not wait for.

// RowLineCommand is the hidden qm command that process runs: qm row-line TEXT.
const RowLineCommand = "row-line"

// rowAgterm is the agterm the line goes to; tests replace it.
var rowAgterm = launch.Agterm{Bin: "agtermctl", Run: launch.Exec}

var (
	// rowLineRecheck is how long the line is taken to stand on the row before
	// it is read again: agterm keeps no info line across a relaunch.
	rowLineRecheck = 5 * time.Minute
	// rowUpdateTime is all the time the update process has.
	rowUpdateTime = 10 * time.Second
)

const (
	// rowLineStep is how many points the share moves before the line is
	// written again, so a tool call rarely starts an update.
	rowLineStep = 5
	// rowLineWarn is how many points under the handoff percent the line
	// turns orange.
	rowLineWarn = 15
)

// rowArgv is the command that puts text on the row: this qm's row-line. Tests
// replace it.
var rowArgv = func(text string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("info line: find qm: %w", err)
	}
	return []string{exe, RowLineCommand, text}, nil
}

// rowLine has the hook start, as its last step, the update of the line of a worker on used of window tokens,
// with its handoff at share of the window, when the line's colour or tier
// changes or the share has moved by rowLineStep points since the last one
// started. Only under agterm: a worker in tmux may have inherited another
// tab's AGTERM_SESSION_ID. A failure is ignored.
func (c *call) rowLine(used, window int, share float64) {
	tab := os.Getenv("AGTERM_SESSION_ID")
	if !c.cfg.WorkerInfoLine() || tab == "" || os.Getenv("TMUX") != "" {
		return
	}
	// Whole tokens, rounded up, as the handoff note's own threshold.
	from := func(share float64) int { return int(math.Ceil(share*float64(window) - 1e-6)) }
	style := "dim: true"
	switch {
	case used >= from(share):
		style = `color: "red"`
	case used >= from(share-rowLineWarn/100.0):
		style = `color: "orange"`
	}
	// The value goes into markdown: only a model and effort qm writes is shown.
	label := ""
	model, effort, _ := strings.Cut(os.Getenv("QM_TIER"), "/")
	if slices.Contains(policy.ModelNames, model) && slices.Contains(policy.ClaudeEfforts, effort) {
		label = model + "/" + effort + " · "
	}
	pct, look := used*100/window, tab+" "+label+style
	if c.st.RowLook == look && pct > c.st.RowPct-rowLineStep && pct < c.st.RowPct+rowLineStep && time.Since(c.st.RowAt) < rowLineRecheck {
		return
	}
	c.st.RowLook, c.st.RowPct, c.st.RowAt = look, pct, time.Now()
	text := fmt.Sprintf("^[%s%d%%](%s)", label, pct, style)
	c.after = func() {
		argv, err := rowArgv(text)
		if err != nil {
			return
		}
		if p, err := startDetached(argv); err == nil && p != nil {
			_ = p.Release()
		}
	}
}

// UpdateRowLine puts text under the row of this tab: it is qm row-line, the
// process rowLine starts. It has rowUpdateTime for all of it, whatever it
// waits for (endRowUpdate). Its failures have nobody to go to: the next change
// of the line tries again.
func UpdateRowLine(text string) {
	tab := os.Getenv("AGTERM_SESSION_ID")
	if tab == "" {
		return
	}
	a := rowAgterm
	// A second agterm's control socket; anything but a path could read as an
	// option.
	if s := os.Getenv("AGTERM_SOCKET"); filepath.IsAbs(s) {
		a.Socket = s
	}
	defer time.AfterFunc(rowUpdateTime, endRowUpdate).Stop()
	_ = a.SetInfoLine(context.Background(), tab, text)
}

// endRowUpdate ends the update process at its deadline, and agtermctl with it:
// they share the process group rowLine started it to lead. A qm row-line run
// by hand may share its caller's group, which is left alone.
func endRowUpdate() {
	if pid := os.Getpid(); syscall.Getpgrp() == pid && syscall.Kill(-pid, syscall.SIGKILL) == nil {
		select {} // until the signal lands: an exit could overtake it
	}
	os.Exit(1)
}
