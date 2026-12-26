package launch

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
)

// PageSpot is where a coordinator's page stands in agterm: Found says the
// coordinator's tab is listed, Panes are its panes' ids (the main pane
// first), Rows the ids of the page rows (content "page") that show the page
// file: qm's rows; another page, or a row the owner made, never matches.
// Panels are the other sessions that show the file, as a floating panel
// over their terminal: never closed, only reloaded.
type PageSpot struct {
	Found  bool
	Panes  []string
	Rows   []string
	Panels []string
}

// pageNode is a session of agterm's tree as the page reads it.
type pageNode struct {
	ID       string `json:"id"`
	Content  string `json:"content"`
	Surfaces []struct {
		Kind   string `json:"kind"`
		PaneID string `json:"paneID"`
	} `json:"surfaces"`
	HTMLOverlays []struct {
		File string `json:"file"`
	} `json:"htmlOverlays"`
}

// windowTree is one window's tree as the pages read it: its sessions, and the
// file its sidebar panel shows ("" for no panel, and for one that names no
// file or failed to load, which nobody can tell is qm's).
type windowTree struct {
	nodes []pageNode
	panel string
}

// windowTree reads window's tree ("" for the front window).
func (a Agterm) windowTree(ctx context.Context, window string) (windowTree, error) {
	args := []string{"tree", "--json"}
	if window != "" {
		args = append(args, "--window", window)
	}
	raw, err := a.call(ctx, "tree", args...)
	if err != nil {
		return windowTree{}, err
	}
	var res struct {
		Tree struct {
			Workspaces []struct {
				Sessions []pageNode `json:"sessions"`
			} `json:"workspaces"`
			SidebarPanel struct {
				File  string `json:"file"`
				State string `json:"state"`
			} `json:"sidebarPanel"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return windowTree{}, err
	}
	var t windowTree
	if p := res.Tree.SidebarPanel; p.State != "failed" {
		t.panel = p.File
	}
	for _, ws := range res.Tree.Workspaces {
		t.nodes = append(t.nodes, ws.Sessions...)
	}
	return t, nil
}

// pageNodes reads the sessions of every open window (the front one's when
// the windows cannot be listed).
func (a Agterm) pageNodes(ctx context.Context) ([]pageNode, error) {
	windows, _, err := a.openWindows(ctx)
	if err != nil || len(windows) == 0 {
		windows = []string{""}
	}
	var out []pageNode
	var firstErr error
	for _, w := range windows {
		t, err := a.windowTree(ctx, w)
		if err == nil {
			out = append(out, t.nodes...)
			continue
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		// A window not read could hold the row: no answer rather than a
		// wrong one.
		return nil, fmt.Errorf("agterm: %w", firstErr)
	}
	return out, nil
}

// sameFile says whether paths a and b name the same file, links resolved.
func sameFile(a, b string) bool {
	if a == b {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// PageSpot finds the tab tab and the rows that show file, in every window.
func (a Agterm) PageSpot(ctx context.Context, tab, file string) (PageSpot, error) {
	nodes, err := a.pageNodes(ctx)
	if err != nil {
		return PageSpot{}, err
	}
	var s PageSpot
	for _, n := range nodes {
		if n.ID == tab {
			s.Found = true
			for _, kind := range []string{"left", "right"} {
				for _, f := range n.Surfaces {
					if f.Kind == kind && f.PaneID != "" {
						s.Panes = append(s.Panes, f.PaneID)
					}
				}
			}
			continue
		}
		for _, o := range n.HTMLOverlays {
			if !sameFile(o.File, file) {
				continue
			}
			if n.Content == "page" {
				s.Rows = append(s.Rows, n.ID)
			} else {
				s.Panels = append(s.Panels, n.ID)
			}
			break
		}
	}
	return s, nil
}

// OpenCompanion runs: agtermctl session overlay open --html FILE --cwd DIR
// --companion --js --target PARENT --json, which makes a page row under
// PARENT without selecting it, and returns the row's id. DIR is FILE's
// folder: without it the page has no file origin, and agterm refuses it
// localStorage, where the page keeps what the owner typed across a reload
// (verified on agterm 0.45.0).
func (a Agterm) OpenCompanion(ctx context.Context, file, parent string) (string, error) {
	raw, err := a.call(ctx, "session overlay open", "session", "overlay", "open", "--html", file, "--cwd", filepath.Dir(file), "--companion", "--js", "--target", parent, "--json")
	if err != nil {
		return "", fmt.Errorf("agterm: %w", err)
	}
	var res struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || res.ID == "" {
		return "", fmt.Errorf("agterm: %s session overlay open returned no row id", a.Bin)
	}
	return res.ID, nil
}

// OpenPanel runs: agtermctl session overlay open --html FILE --cwd DIR --js
// --size-percent N --target SESSION --json, the page as a floating panel
// (DIR as for OpenCompanion).
func (a Agterm) OpenPanel(ctx context.Context, file, session string, percent int) error {
	return a.simple(ctx, "session overlay open", "session", "overlay", "open", "--html", file, "--cwd", filepath.Dir(file), "--js", "--size-percent", strconv.Itoa(percent), "--target", session, "--json")
}

// ReloadPage runs: agtermctl session overlay reload --target ROW --json.
func (a Agterm) ReloadPage(ctx context.Context, row string) error {
	return a.simple(ctx, "session overlay reload", "session", "overlay", "reload", "--target", row, "--json")
}

// Rename runs: agtermctl session rename NAME --target ID --json.
func (a Agterm) Rename(ctx context.Context, id, name string) error {
	return a.simple(ctx, "session rename", "session", "rename", plain.Line(name), "--target", id, "--json")
}

// Info runs: agtermctl session info TEXT --target ID --json, the line under
// the session's name.
func (a Agterm) Info(ctx context.Context, id, text string) error {
	return a.simple(ctx, "session info", "session", "info", strings.TrimSpace(plain.Line(text)), "--target", id, "--json")
}

// Status runs: agtermctl session status STATUS --target ID --json (idle,
// active, completed or blocked; idle clears it).
func (a Agterm) Status(ctx context.Context, id, status string) error {
	return a.simple(ctx, "session status", "session", "status", status, "--target", id, "--json")
}

// Seen runs: agtermctl session seen --target ID --json, which clears the
// session's unseen-notification count without moving the selection or focus.
func (a Agterm) Seen(ctx context.Context, id string) error {
	return a.simple(ctx, "session seen", "session", "seen", "--target", id, "--json")
}

// Tabs lists the sessions of every open agterm window (of the frontmost alone
// when the window list cannot be read).
func (a Agterm) Tabs(ctx context.Context) ([]SessionRef, error) {
	refs, _, err := a.allSessions(ctx)
	return refs, err
}

// NotifySession runs: agtermctl notify BODY --title TITLE --target ID
// --json; a click on the banner shows that session.
func (a Agterm) NotifySession(ctx context.Context, id, title, body string) error {
	body = plain.Line(body)
	if strings.HasPrefix(body, "-") {
		body = " " + body // never read as a flag
	}
	return a.simple(ctx, "notify", "notify", body, "--title", plain.Line(title), "--target", id, "--json")
}

// Mail is one message of an agterm mailbox.
type Mail struct {
	ID   string `json:"id"`
	Body string `json:"body"`
}

// ReadMail reads, without taking it, the mail of pane as (SESSION:PANE-ID):
// agtermctl msg read --as AS --json, at most 32 messages, the oldest first.
// A message stays until AckMail takes it.
func (a Agterm) ReadMail(ctx context.Context, as string) ([]Mail, error) {
	raw, err := a.call(ctx, "msg read", "msg", "read", "--as", as, "--json")
	if err != nil {
		return nil, fmt.Errorf("agterm: %w", err)
	}
	var res struct {
		Messages []Mail `json:"messages"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("agterm: %s msg read: unexpected result: %w", a.Bin, err)
	}
	return res.Messages, nil
}

// AckMail takes messages ids out of as's mailbox: agtermctl msg ack ID...
// --as AS --json.
func (a Agterm) AckMail(ctx context.Context, as string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	args := append([]string{"msg", "ack"}, ids...)
	return a.simple(ctx, "msg ack", append(args, "--as", as, "--json")...)
}

// simple runs a command whose result is not read.
func (a Agterm) simple(ctx context.Context, verb string, args ...string) error {
	if _, err := a.call(ctx, verb, args...); err != nil {
		return fmt.Errorf("agterm: %w", err)
	}
	return nil
}
