package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

const focusUsage = `usage:
  qm focus [--off]

Shows only this project's sessions in the sidebar of the agterm window it runs
in: the list qm keeps of the coordinator's tab and the unfinished workers'
tabs. --off returns the sidebar to the workspace tree. Run it inside agterm, or
bind it to a key in keymap.conf (see the README).
`

func init() {
	commands["focus"] = command{"show only this project's sessions in agterm's sidebar: qm focus [--off]", runFocus}
}

// runFocus runs qm focus. Exit 0 when the sidebar was changed; 1 when it was
// not; 2 on bad input.
func runFocus(args []string, stdout, stderr io.Writer) int {
	if isHelp(args) {
		_, _ = fmt.Fprint(stdout, focusUsage)
		return 0
	}
	off := len(args) == 1 && args[0] == "--off"
	if len(args) > 0 && !off {
		_, _ = fmt.Fprint(stderr, focusUsage)
		return 2
	}
	if err := focus(off, stdout); err != nil {
		printErr(stderr, "qm focus", err)
		return 1
	}
	return 0
}

func focus(off bool, stdout io.Writer) error {
	// A command bound in keymap.conf gets AGT_SESSION_ID and AGT_SOCKET, set
	// for the session the key was pressed in; an agterm session has
	// AGTERM_SESSION_ID.
	// pageCtl reaches the agterm of AGT_SOCKET or AGTERM_SOCKET.
	ctl := pageCtl()
	session := upEnv("AGT_SESSION_ID")
	if session == "" {
		session = upEnv("AGTERM_SESSION_ID")
	}
	if session == "" {
		return errors.New("not inside agterm: run it in an agterm session, or bind it to a key in keymap.conf")
	}
	ctx, cancel := context.WithTimeout(context.Background(), projectionTimeout)
	defer cancel()
	if off {
		w, err := windowOf(ctx, ctl, session)
		if err != nil {
			return err
		}
		return ctl.ShowTree(ctx, w.ID)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if !cfg.UpProjection() {
		return errors.New("qm focus is off: up.projection is false in the config")
	}
	p, ok, err := projectHere()
	if err != nil {
		return err
	}
	if !ok {
		return errNoProject
	}
	// Set first: a window closed and opened again has lost its lists.
	window, err := listProject(ctx, ctl, p.ID)
	if err != nil {
		return err
	}
	name := projectionName(p)
	if window == "" {
		return fmt.Errorf("no list %s: the coordinator's tab is not open in agterm", name)
	}
	w, err := windowOf(ctx, ctl, session)
	if err != nil {
		return err
	}
	if w.ID != window {
		return fmt.Errorf("qm keeps the list %s in the window that holds the coordinator's tab, not in this one", name)
	}
	if err := ctl.ShowProjection(ctx, w.ID, name); err != nil {
		return err
	}
	printLine(stdout, "the sidebar shows the list %s; qm focus --off returns to the tree", name)
	return nil
}

// windowOf is the window that holds agterm session id.
func windowOf(ctx context.Context, ctl launch.Agterm, id string) (launch.Window, error) {
	windows, err := ctl.Windows(ctx)
	if i := holding(windows, id); i >= 0 {
		return windows[i], nil
	}
	if err != nil {
		return launch.Window{}, err
	}
	return launch.Window{}, fmt.Errorf("agterm lists no session %s", id)
}

// holding is the index of the window that holds session id; -1 when none does.
func holding(windows []launch.Window, id string) int {
	return slices.IndexFunc(windows, func(w launch.Window) bool { return slices.Contains(w.Sessions, id) })
}
