package launch

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

// windowBudget is the time one window has for its tree and for what is done
// with it, within the caller's deadline, so that a window that hangs does not
// take the others with it; tests shorten it.
var windowBudget = 1500 * time.Millisecond

// ErrNoPanels: this agtermctl does not know the sidebar panel.
var ErrNoPanels = errors.New("this agterm has no sidebar panel; update it to 0.48 or later")

// SidebarView is what the open windows show: Files are the files of their
// sidebar panels, nodes their sessions. A window that could not be read is
// left out.
type SidebarView struct {
	Files []string
	nodes []pageNode
}

// Shows says whether a window's panel shows file.
func (v SidebarView) Shows(file string) bool {
	return slices.ContainsFunc(v.Files, func(f string) bool { return sameFile(f, file) })
}

// Session is id when it is the full id of a session, exactly, else "":
// agterm takes a prefix of an id too, and would select another session.
func (v SidebarView) Session(id string) string {
	if slices.ContainsFunc(v.nodes, func(n pageNode) bool { return n.ID == id }) {
		return id
	}
	return ""
}

// PageRow is the page row that shows file, "" when none does.
func (v SidebarView) PageRow(file string) string {
	for _, n := range v.nodes {
		if n.Content != "page" {
			continue
		}
		for _, o := range n.HTMLOverlays {
			if o.File != "" && sameFile(o.File, file) {
				return n.ID
			}
		}
	}
	return ""
}

// Sidebar reads the open windows' sidebar panels and sessions, each window
// within windowBudget.
func (a Agterm) Sidebar(ctx context.Context) (SidebarView, error) {
	var v SidebarView
	windows, _, err := a.openWindows(ctx)
	if err != nil {
		return v, fmt.Errorf("agterm: %w", err)
	}
	for _, w := range windows {
		wctx, cancel := context.WithTimeout(ctx, windowBudget)
		t, err := a.windowTree(wctx, w)
		cancel()
		if err != nil {
			continue
		}
		v.nodes = append(v.nodes, t.nodes...)
		if t.panel != "" {
			v.Files = append(v.Files, t.panel)
		}
	}
	return v, nil
}

// EachSidebar calls do for each open window, right after reading whether its
// sidebar panel shows file (ours), and joins the errors. The reading and do
// have windowBudget for each window, in the context do gets. agterm 0.49 has no
// reload or close that names the page it means, so a page docked between that
// reading and what do runs is taken for the one read: a gap of one call, as
// for a tint.
func (a Agterm) EachSidebar(ctx context.Context, file string, do func(ctx context.Context, window string, ours bool) error) error {
	windows, _, err := a.openWindows(ctx)
	if err != nil {
		return fmt.Errorf("agterm: %w", err)
	}
	var errs []error
	for _, w := range windows {
		wctx, cancel := context.WithTimeout(ctx, windowBudget)
		t, err := a.windowTree(wctx, w)
		if err != nil {
			err = fmt.Errorf("agterm: %w", err)
		} else {
			err = do(wctx, w, t.panel != "" && sameFile(t.panel, file))
		}
		cancel()
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// OpenSidebarPanel runs: agtermctl sidebar panel open --html FILE --height N
// --window WINDOW. It replaces the panel the window has. The page gets no
// script and no folder to read.
func (a Agterm) OpenSidebarPanel(ctx context.Context, file string, height int, window string) error {
	return a.sidebarPanel(ctx, "open", "--html", file, "--height", strconv.Itoa(height), "--window", window)
}

// ReloadSidebarPanel runs: agtermctl sidebar panel reload --window WINDOW.
func (a Agterm) ReloadSidebarPanel(ctx context.Context, window string) error {
	return a.sidebarPanel(ctx, "reload", "--window", window)
}

// ExpandSidebarPanel runs: agtermctl sidebar panel expand --window WINDOW,
// which shows a folded panel again.
func (a Agterm) ExpandSidebarPanel(ctx context.Context, window string) error {
	return a.sidebarPanel(ctx, "expand", "--window", window)
}

// CloseSidebarPanel runs: agtermctl sidebar panel close --window WINDOW.
func (a Agterm) CloseSidebarPanel(ctx context.Context, window string) error {
	return a.sidebarPanel(ctx, "close", "--window", window)
}

func (a Agterm) sidebarPanel(ctx context.Context, args ...string) error {
	err := a.simple(ctx, "sidebar panel "+args[0], append(append([]string{"sidebar", "panel"}, args...), "--json")...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == usageExit {
		return ErrNoPanels
	}
	return err
}
