package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

const (
	upCoordID  = "00000000-0000-4000-8000-0000000000c1"
	upWorkerID = "00000000-0000-4000-8000-0000000000a1"
)

// upAgterm answers agtermctl like the app and records every call; a session
// new whose --name is fail fails.
type upAgterm struct {
	calls []string
	fail  string
	n     int
	// open are the sessions tree --json lists in the workspace "proj", by
	// id, with their names; the ids in idle list a foregroundShell.
	open map[string]string
	idle map[string]bool
	// fg are the foreground argv of the sessions, by id.
	fg map[string][]string
	// split lists the tabs split into several panes.
	split map[string]bool
	// showNew lists the sessions session new opens, as agterm does.
	showNew bool
	// tint is the tint of each tab, "COLOR ON" as session tint was told;
	// failTint fails every session tint.
	tint     map[string]string
	failTint string
	// onTint runs before a session tint changes a tab.
	onTint func(id string)
	// failClose fails every session close.
	failClose bool
	// elsewhere are the sessions of a second window, "win2"; none without it.
	elsewhere []string
	// lists are the sidebar projections of each window ("win", "win2") by
	// name, shown the one each window shows; failList fails every set.
	lists    map[string]map[string][]string
	shown    map[string]string
	failList error
	// unread is a window whose tree is not answered.
	unread string
	// never picks the calls agterm neither does nor answers, lost those it
	// does and then does not answer. Either ends only with its context.
	never, lost func(call string) bool
	// refuse answers every session type with agterm's refusal.
	refuse bool
	// typed is what was typed into each tab, by its id.
	typed map[string]string
}

// inWindow says whether window holds session id.
func (f *upAgterm) inWindow(window, id string) bool {
	if window == "win2" {
		return slices.Contains(f.elsewhere, id)
	}
	_, ok := f.open[id]
	return ok
}

// listCalls is every call about the sidebar.
func (f *upAgterm) listCalls() []string {
	return slices.DeleteFunc(slices.Clone(f.calls), func(c string) bool { return !strings.HasPrefix(c, "sidebar ") })
}

// sidebar answers agtermctl sidebar as agterm does: a set with one id that is
// not a session of the window is refused whole.
func (f *upAgterm) sidebar(args []string) error {
	window := args[slices.Index(args, "--window")+1]
	if args[1] == "mode" {
		delete(f.shown, window)
		return nil
	}
	rest := args[slices.Index(args, "--")+1:]
	name := rest[0]
	if args[2] != "set" {
		if _, ok := f.lists[window][name]; !ok {
			return errors.New("agtermctl: unknown projection: " + name)
		}
		if args[2] == "delete" {
			delete(f.lists[window], name)
			if f.shown[window] == name {
				delete(f.shown, window)
			}
			return nil
		}
		if f.shown == nil {
			f.shown = map[string]string{}
		}
		f.shown[window] = name
		return nil
	}
	if f.failList != nil {
		return f.failList
	}
	for _, id := range rest[1:] {
		if !f.inWindow(window, id) {
			return errors.New("agtermctl: no such session: " + id)
		}
	}
	if f.lists == nil {
		f.lists = map[string]map[string][]string{}
	}
	if f.lists[window] == nil {
		f.lists[window] = map[string][]string{}
	}
	f.lists[window][name] = slices.Clone(rest[1:])
	return nil
}

// tab shows session id as a tab whose foreground is argv, tinted ("" for
// untinted, else "COLOR ON").
func (f *upAgterm) tab(id, tint string, argv ...string) {
	f.show(id)
	if f.fg == nil {
		f.fg = map[string][]string{}
	}
	if len(argv) > 0 {
		f.fg[id] = argv
	}
	f.setTint(id, tint)
}

func (f *upAgterm) setTint(id, tint string) {
	if f.tint == nil {
		f.tint = map[string]string{}
	}
	f.tint[id] = tint
}

// tintCalls is every session tint call.
func (f *upAgterm) tintCalls() []string {
	return slices.DeleteFunc(slices.Clone(f.calls), func(c string) bool { return !strings.HasPrefix(c, "session tint ") })
}

// show lists the sessions ids (named like their id) in the workspace "proj".
func (f *upAgterm) show(ids ...string) {
	if f.open == nil {
		f.open = map[string]string{}
	}
	for _, id := range ids {
		f.open[id] = id
	}
}

// showIdle lists the session ids like show, each an idle shell: what a tab
// whose Claude session ended shows.
func (f *upAgterm) showIdle(ids ...string) {
	f.show(ids...)
	if f.idle == nil {
		f.idle = map[string]bool{}
	}
	for _, id := range ids {
		f.idle[id] = true
	}
}

// acted is every call but the read-only listings and the tints.
func (f *upAgterm) acted() []string {
	return slices.DeleteFunc(slices.Clone(f.calls), func(c string) bool {
		return strings.HasPrefix(c, "tree --json") || c == "window list --json" || strings.HasPrefix(c, "session tint ") || strings.HasPrefix(c, "sidebar ")
	})
}

func (f *upAgterm) run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if f.never != nil && f.never(call) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	lost := f.lost != nil && f.lost(call)
	if lost && len(args) >= 2 && args[0] == "session" && args[1] == "close" {
		delete(f.open, args[slices.Index(args, "--target")+1])
	}
	result := any(map[string]any{})
	switch {
	case len(args) >= 2 && args[0] == "session" && args[1] == "new":
		if name := args[slices.Index(args, "--name")+1]; name == f.fail {
			return nil, errors.New("agtermctl: session new failed")
		}
		f.n++
		result = map[string]string{"id": fmt.Sprintf("s-%d", f.n)}
		if f.showNew {
			f.show(fmt.Sprintf("s-%d", f.n))
		}
	case len(args) >= 2 && args[0] == "session" && args[1] == "close" && f.failClose:
		return nil, errors.New("agtermctl: session close failed")
	case len(args) >= 2 && args[0] == "session" && args[1] == "type":
		// typed into a session: answered ok.
		if f.refuse {
			return []byte(`{"ok":false,"error":"no such session"}`), nil
		}
		if f.typed == nil {
			f.typed = map[string]string{}
		}
		f.typed[args[slices.Index(args, "--target")+1]] += args[len(args)-1]
	case len(args) >= 2 && args[0] == "workspace" && args[1] == "new":
		result = map[string]string{"id": "w-new"}
	case len(args) >= 2 && args[0] == "window" && args[1] == "list":
		windows := []any{map[string]any{"id": "win", "open": true}}
		if f.elsewhere != nil {
			windows = append(windows, map[string]any{"id": "win2", "open": true})
		}
		result = map[string]any{"windows": windows}
	case len(args) >= 2 && args[0] == "sidebar":
		if err := f.sidebar(args); err != nil {
			return nil, err
		}
	case len(args) >= 3 && args[0] == "session" && args[1] == "tint":
		id := args[slices.Index(args, "--target")+1]
		if f.failTint != "" {
			return nil, errors.New("agtermctl: " + f.failTint)
		}
		if f.onTint != nil {
			f.onTint(id)
		}
		if args[2] == "clear" {
			f.setTint(id, "")
		} else {
			f.setTint(id, args[2]+" "+args[slices.Index(args, "--on")+1])
		}
	case args[0] == "tree":
		window := "win"
		if i := slices.Index(args, "--window"); i >= 0 {
			window = args[i+1]
		}
		if window == f.unread {
			return nil, errors.New("agtermctl: tree timed out")
		}
		var sessions []any
		open := f.open
		if window == "win2" {
			open = map[string]string{}
			for _, id := range f.elsewhere {
				open[id] = id
			}
		}
		for id, name := range open {
			sess := map[string]string{"id": id, "name": name}
			entry := map[string]any{}
			for k, v := range sess {
				entry[k] = v
			}
			if f.idle[id] {
				entry["foregroundShell"] = "zsh"
			}
			if fg, ok := f.fg[id]; ok {
				entry["foreground"] = fg
			}
			if f.split[id] {
				entry["split"] = true
			}
			if color, on, ok := strings.Cut(f.tint[id], " "); ok {
				entry["tint"], entry["tintOn"] = color, strings.Split(on, ",")
			}
			sessions = append(sessions, entry)
		}
		tree := map[string]any{"workspaces": []any{map[string]any{"name": "proj", "sessions": sessions}}}
		var lists []any
		for name, ids := range f.lists[window] {
			// agterm lists the members it still holds.
			live := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !f.inWindow(window, id) })
			lists = append(lists, map[string]any{"name": name, "sessions": live})
		}
		if lists != nil {
			tree["projections"] = lists
		}
		result = map[string]any{"tree": tree}
	}
	if lost {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return json.Marshal(map[string]any{"ok": true, "result": result})
}

// upMachine is a hermetic machine for qm up: state, config and Claude folders
// in temporary folders, a project folder trusted by Claude Code, a fake
// agterm, ps listing nothing, and no git or gh.
type upMachine struct {
	root   string
	claude string
	term   *upAgterm
}

func newUpMachine(t *testing.T) *upMachine {
	t.Helper()
	routeHermetic(t)
	t.Setenv("AGTERM_SESSION_ID", "")
	// Nor the agterm the tests may run in: its socket, or a keymap command's.
	t.Setenv("AGTERM_SOCKET", "")
	t.Setenv("AGT_SOCKET", "")
	t.Setenv("AGT_SESSION_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("QM_PROJECT_ID", "")
	m := &upMachine{claude: filepath.Join(t.TempDir(), "claude"), term: &upAgterm{}}
	swap(t, &upSleep, func(time.Duration) {})
	t.Setenv("CLAUDE_CONFIG_DIR", m.claude)
	t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The folder is named as the saved project's label (project), so qm up
	// does not rename it (up.RenameLabel).
	m.root = filepath.Join(root, "proj")
	if err := os.Mkdir(m.root, 0o755); err != nil {
		t.Fatal(err)
	}
	m.fixture(t, "claude.json", filepath.Join(m.claude, ".claude.json"))
	// Claude Code's sessions folder exists, so a first run can see that no
	// session runs.
	if err := os.MkdirAll(filepath.Join(m.claude, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	swap(t, &upPick, func(string) (launch.Launcher, error) {
		// As launch.PickUp: inside agterm, new tabs open after qm's own.
		return launch.Agterm{Bin: "agtermctl", Run: m.term.run, Anchor: os.Getenv("AGTERM_SESSION_ID")}, nil
	})
	swap(t, &upAgtermCtl, launch.Agterm{Bin: "agtermctl", Run: m.term.run})
	swapProcs(t, func() ([]claudecode.Proc, error) { return nil, nil })
	swap(t, &upRun, func(context.Context, string, string, ...string) ([]byte, error) {
		return nil, errors.New("not here")
	})
	swap(t, &upTerminal, func() bool { return false })
	swap(t, &upGhNote, func() string { return "" })
	swap(t, &upWorkDir, func() (string, error) { return m.root, nil })
	swap(t, &upAgtermPin, func(_ context.Context, id string) error {
		m.term.calls = append(m.term.calls, "pin "+id)
		return nil
	})
	swap(t, &upTmuxWindow, func(string) (string, error) { return "", errors.New("no tmux") })
	swap(t, &upClaudeVersion, func() (string, error) { return "2.1.332 (Claude Code)", nil })
	return m
}

// swapProcs fakes the process list for every reader of it: upProcs and a
// detection's upProcsCtx.
func swapProcs(t *testing.T, f func() ([]claudecode.Proc, error)) {
	t.Helper()
	swap(t, &upProcs, f)
	swap(t, &upProcsCtx, func(context.Context) ([]claudecode.Proc, error) { return f() })
}

func swap[T any](t *testing.T, v *T, to T) {
	t.Helper()
	old := *v
	*v = to
	t.Cleanup(func() { *v = old })
}

// fixture copies testdata/up/<name> to dst with @ROOT@ replaced.
func (m *upMachine) fixture(t *testing.T, name, dst string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "up", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, bytes.ReplaceAll(b, []byte("@ROOT@"), []byte(m.root)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// project records a project at m.root whose coordinator has a transcript.
func (m *upMachine) project(t *testing.T) up.Project {
	t.Helper()
	p := up.Project{
		ID: up.ProjectID(m.root), Root: m.root, Workspace: "proj", Launcher: "agterm",
		ClaudeArgs:  []string{"--permission-mode", "acceptEdits"},
		Coordinator: up.Session{ID: upCoordID, Name: "proj-coord", Started: time.Now().Add(-5 * time.Hour)},
	}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	m.fixture(t, "coord.jsonl", filepath.Join(m.claude, "projects", "p", upCoordID+".jsonl"))
	return p
}

// worker logs a worker Record of p with a launch profile and a transcript.
func (m *upMachine) worker(t *testing.T, p up.Project, name string) {
	t.Helper()
	r := route.Record{
		Time: time.Now().UTC().Add(-time.Hour), Kind: "worker", Name: name, Cwd: m.root,
		UpProject: p.ID, ClaudeSession: upWorkerID,
		Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}, Profile: &route.Profile{
			Autocompact: 150000, PluginsOn: []string{"qm-worker"}, PluginDirs: []string{"/old/qm-worker"},
		}},
	}
	if err := declog.Append(r); err != nil {
		t.Fatal(err)
	}
	m.fixture(t, "coord.jsonl", filepath.Join(m.claude, "projects", "p", upWorkerID+".jsonl"))
}

func loadProject(t *testing.T, root string) up.Project {
	t.Helper()
	p, ok, err := up.Load(root)
	if err != nil || !ok {
		t.Fatalf("load: %v, %v", ok, err)
	}
	return p
}

func upKinds(t *testing.T) []string {
	t.Helper()
	recs, err := declog.Read(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range recs {
		if r.Kind == "up" {
			out = append(out, r.Name+" "+r.Action)
		}
	}
	return out
}

func TestUpCLIFirstRun(t *testing.T) {
	m := newUpMachine(t)
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--", "--permission-mode", "acceptEdits"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	p := loadProject(t, m.root)
	if !slices.Equal(p.ClaudeArgs, []string{"--permission-mode", "acceptEdits"}) || p.Sessions[p.Coordinator.ID].ID != "s-1" {
		t.Errorf("project = %+v", p)
	}
	// Under agterm the project has no workspace of its own: no line names one.
	if !strings.Contains(out.String(), "started coordinator "+p.Coordinator.Name+" (agterm s-1)") || strings.Contains(out.String(), "workspace") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestUpCLIRefusesResumeArg(t *testing.T) {
	m := newUpMachine(t)
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--", "--resume", upCoordID}, &out, &errb); code != 2 {
		t.Errorf("exit %d, want 2; stderr %q", code, errb.String())
	}
	if len(m.term.calls) != 0 {
		t.Errorf("agtermctl called: %v", m.term.calls)
	}
}

func TestUpDryRunStartsNothing(t *testing.T) {
	m := newUpMachine(t)
	m.project(t)
	before := loadProject(t, m.root)
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--dry-run", "--", "--model", "opus"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{"ROLE", "proj-coord", "resume (cold)", "dry run: nothing started"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, out.String())
		}
	}
	if len(m.term.acted()) != 0 || len(upKinds(t)) != 0 {
		t.Errorf("a dry run acted: agtermctl %v, Records %v", m.term.calls, upKinds(t))
	}
	if after := loadProject(t, m.root); !slices.Equal(after.ClaudeArgs, before.ClaudeArgs) || !after.Updated.Equal(before.Updated) {
		t.Errorf("a dry run changed the state: %+v", after)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster", "launch")); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote scripts: %v", err)
	}
}

func TestUpFirstRunDryRunWritesNothing(t *testing.T) {
	m := newUpMachine(t)
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--dry-run"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "first run in "+m.root) || len(m.term.calls) != 0 {
		t.Errorf("stdout %q, agtermctl %v", out.String(), m.term.calls)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster")); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote state: %v", err)
	}
}

func TestUpNoTerminalNeedsYes(t *testing.T) {
	m := newUpMachine(t)
	m.project(t)
	var out, errb bytes.Buffer
	if code := run([]string{"up"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "--yes") {
		t.Errorf("exit %d, stderr %q; want 1 and a hint to --yes", code, errb.String())
	}
	if len(m.term.acted()) != 0 {
		t.Errorf("started without asking: %v", m.term.calls)
	}

	out.Reset()
	errb.Reset()
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 0 {
		t.Fatalf("--yes: exit %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "resumed proj-coord (agterm s-1)") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestUpAsksOnATerminal(t *testing.T) {
	m := newUpMachine(t)
	m.project(t)
	swap(t, &upTerminal, func() bool { return true })
	swap[io.Reader](t, &upStdin, strings.NewReader("n\n"))
	var out, errb bytes.Buffer
	if code := run([]string{"up"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Proceed? [y/N] nothing started") {
		t.Errorf("exit %d, stdout %q", code, out.String())
	}
	if len(m.term.acted()) != 0 {
		t.Errorf("started after no: %v", m.term.calls)
	}
}

// Without a launcher, a worker's script is printed with its warning: one
// that starts without a recorded MCP server says so before it is run.
func TestUpNoLauncherPrintsWorkerWarnings(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w1")
	recs, err := declog.Read(time.Time{})
	if err != nil || len(recs) == 0 {
		t.Fatalf("records %v, %v", recs, err)
	}
	r := recs[len(recs)-1]
	r.Time = r.Time.Add(time.Minute)
	r.Decision.Profile.MCP = []route.MCPServer{{Name: "gone", Config: filepath.Join(m.root, "gone.json")}}
	if err := declog.Append(r); err != nil {
		t.Fatal(err)
	}
	swap(t, &upPick, func(string) (launch.Launcher, error) { return nil, launch.ErrNoLauncher })
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %q", code, errb.String())
	}
	if want := "qm up: warning: w1: its recorded MCP server gone is not a project_mcp or mcp catalogue file of the config: started without it"; !strings.Contains(errb.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, errb.String())
	}
}

func TestUpNoLauncherPrintsScripts(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w1")
	swap(t, &upPick, func(string) (launch.Launcher, error) { return nil, launch.ErrNoLauncher })
	var out, errb bytes.Buffer
	// Without a launcher qm up still records the new sessions' ids: it asks.
	if code := run([]string{"up"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "--yes") || strings.Contains(out.String(), "/bin/sh ") {
		t.Fatalf("no --yes: exit %d, stdout %q, stderr %q; want 1 and a hint to --yes", code, out.String(), errb.String())
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %q", code, errb.String())
	}
	var lines []string
	for l := range strings.Lines(out.String()) {
		if strings.HasPrefix(l, "/bin/sh ") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 2 {
		t.Errorf("want one /bin/sh line per session, got:\n%s", out.String())
	}
	if after := loadProject(t, m.root); len(after.Sessions) != 0 {
		t.Errorf("recorded as started: %+v", after.Sessions)
	}
	// Only the coordinator's resume, which gets the default model: an
	// adoption reads it there (withoutDefaultModel).
	if k := upKinds(t); len(k) != 1 || k[0] != "proj-coord script" {
		t.Errorf("logged %v, want only the coordinator's script Record", k)
	}
}

func TestUpPsFailureStopsBeforeStart(t *testing.T) {
	m := newUpMachine(t)
	m.project(t)
	swapProcs(t, func() ([]claudecode.Proc, error) { return nil, errors.New("ps: not permitted") })
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "nothing started") {
		t.Errorf("exit %d, stderr %q", code, errb.String())
	}
	if len(m.term.calls) != 0 {
		t.Errorf("started without ps: %v", m.term.calls)
	}
}

func TestUpRefusesWorkerWorktree(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	wt, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := declog.Append(route.Record{Time: time.Now().UTC(), Kind: "worker", Name: "w1", Cwd: wt, UpProject: p.ID, ClaudeSession: upWorkerID}); err != nil {
		t.Fatal(err)
	}
	swap(t, &upWorkDir, func() (string, error) { return wt, nil })
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "this is worker w1's worktree; run qm up in "+m.root) {
		t.Errorf("exit %d, stderr %q", code, errb.String())
	}
	if len(m.term.calls) != 0 {
		t.Errorf("started: %v", m.term.calls)
	}
}

func TestUpOneFailureExits1(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w1")
	m.term.fail = "w1"
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "resumed proj-coord (agterm s-1)") || !strings.Contains(errb.String(), "qm up: w1: agterm: ") {
		t.Errorf("stdout %q, stderr %q", out.String(), errb.String())
	}
	if after := loadProject(t, m.root); after.Sessions[upCoordID].ID != "s-1" || len(after.Sessions) != 1 {
		t.Errorf("state sessions = %+v, want the coordinator only", after.Sessions)
	}
}

func TestUpDone(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w1")
	var out, errb bytes.Buffer
	if code := run([]string{"up", "done", "w1"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if _, ok := loadProject(t, m.root).Done[upWorkerID]; !ok {
		t.Errorf("w1 not marked done")
	}
	if code := run([]string{"up", "done", "nobody"}, &out, &errb); code != 2 {
		t.Errorf("unknown worker: exit %d, want 2", code)
	}

	// A later qm up skips it.
	out.Reset()
	if code := run([]string{"up", "--dry-run"}, &out, &errb); code != 0 || strings.Contains(out.String(), "finished: marked done") ||
		!strings.Contains(out.String(), "1 finished worker not shown (qm up --all lists it)") {
		t.Errorf("exit %d, plan:\n%s", code, out.String())
	}
	out.Reset()
	if code := run([]string{"up", "--dry-run", "--all"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "finished: marked done") {
		t.Errorf("--all: exit %d, plan:\n%s", code, out.String())
	}
}

func TestUpDoneNoProject(t *testing.T) {
	newUpMachine(t)
	var out, errb bytes.Buffer
	if code := run([]string{"up", "done", "w1"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "no qm up project here") {
		t.Errorf("exit %d, stderr %q", code, errb.String())
	}
}

func writeConfig(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUpEmptyDashDashIsNoArguments(t *testing.T) {
	m := newUpMachine(t)
	writeConfig(t, `{"up":{"claude_args":["--permission-mode","acceptEdits"]}}`)
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--dry-run", "--"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "claude arguments []") {
		t.Errorf("dry run: exit %d, stdout %q", code, out.String())
	}
	if code := run([]string{"up", "--"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if p := loadProject(t, m.root); p.ClaudeArgs == nil || len(p.ClaudeArgs) != 0 {
		t.Errorf("saved claude args = %#v, want none", p.ClaudeArgs)
	}
}

func TestUpArgsReplacedOnlyOnceSaved(t *testing.T) {
	m := newUpMachine(t)
	m.project(t)
	swap(t, &upTerminal, func() bool { return true })
	swap[io.Reader](t, &upStdin, strings.NewReader("n\n"))
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--", "--model", "opus"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if strings.Contains(out.String(), "replaced") || !slices.Equal(loadProject(t, m.root).ClaudeArgs, []string{"--permission-mode", "acceptEdits"}) {
		t.Errorf("declined run replaced the arguments: %q", out.String())
	}
	out.Reset()
	if code := run([]string{"up", "--yes", "--", "--model", "opus"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "coordinator claude arguments replaced: [\"--model\" \"opus\"]") || !slices.Equal(loadProject(t, m.root).ClaudeArgs, []string{"--model", "opus"}) {
		t.Errorf("stdout %q, args %v", out.String(), loadProject(t, m.root).ClaudeArgs)
	}
}

func TestUpLaterRunTmuxAttachHint(t *testing.T) {
	m := newUpMachine(t)
	m.project(t)
	swap(t, &upPick, func(string) (launch.Launcher, error) {
		return launch.Tmux{Bin: "tmux", Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			m.term.calls = append(m.term.calls, strings.Join(args, " "))
			if args[0] == "-u" {
				args = args[1:]
			}
			switch args[0] {
			case "has-session":
				return nil, errors.New("can't find session: proj")
			case "list-windows":
				return nil, errors.New("can't find session: proj")
			}
			return []byte("@7\n"), nil
		}}, nil
	})
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "resumed proj-coord (tmux @7)") || !strings.Contains(out.String(), "attach: tmux attach -t =proj\n") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestUpRepinsAgtermRefUnderTmux(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	p.Sessions = map[string]launch.SessionRef{upCoordID: {Launcher: "agterm", ID: "s-old", Name: "proj-coord"}}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	swapProcs(t, func() ([]claudecode.Proc, error) {
		return []claudecode.Proc{{PID: 501, Cmd: "claude -n proj-coord --resume " + upCoordID}}, nil
	})
	swap(t, &upPick, func(string) (launch.Launcher, error) {
		return launch.Tmux{Bin: "tmux", Run: func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("unexpected") }}, nil
	})
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if !slices.Equal(m.term.acted(), []string{"pin s-old"}) {
		t.Errorf("calls = %v, want the agterm ref pinned again", m.term.calls)
	}
}

func TestUpSelfHoldsAgtermSessionAndTmuxWindow(t *testing.T) {
	newUpMachine(t)
	t.Setenv("AGTERM_SESSION_ID", "s-here")
	t.Setenv("TMUX_PANE", "%3")
	swap(t, &upTmuxWindow, func(pane string) (string, error) {
		if pane != "%3" {
			return "", errors.New("wrong pane")
		}
		return "@9", nil
	})
	if got := selfSessions(); !slices.Equal(got, []string{"s-here", "@9"}) {
		t.Errorf("self = %v", got)
	}
}

func TestUpDoneUsesProjectID(t *testing.T) {
	// A coordinator whose shell sits in a worker's worktree: QM_PROJECT_ID
	// names the project, whatever the current folder.
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w1")
	elsewhere := t.TempDir()
	swap(t, &upWorkDir, func() (string, error) { return elsewhere, nil })
	t.Setenv("QM_PROJECT_ID", p.ID)
	var out, errb bytes.Buffer
	if code := run([]string{"up", "done", "w1"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if _, ok := loadProject(t, m.root).Done[upWorkerID]; !ok {
		t.Errorf("w1 not marked done")
	}
	t.Setenv("QM_PROJECT_ID", "none-00000000")
	if code := run([]string{"up", "done", "w1"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "QM_PROJECT_ID") {
		t.Errorf("unknown project id: exit %d, stderr %q", code, errb.String())
	}
}

func TestUpPlanShowsReuseBeforeAsking(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	p.Sessions = map[string]launch.SessionRef{upCoordID: {Launcher: "agterm", ID: "s-old", Name: "proj-coord"}}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	m.term.open = map[string]string{"s-old": "proj-coord"}
	m.term.idle = map[string]bool{"s-old": true}
	swap(t, &upTerminal, func() bool { return true })
	swap[io.Reader](t, &upStdin, strings.NewReader("n\n"))
	var out, errb bytes.Buffer
	if code := run([]string{"up"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	s := out.String()
	line := "reuse proj-coord (agterm s-old)\n"
	if i, j := strings.Index(s, line), strings.Index(s, "Proceed? [y/N]"); i < 0 || j < i {
		t.Errorf("stdout lacks %q before the question:\n%s", line, s)
	}
	if len(m.term.acted()) != 0 {
		t.Errorf("acted before the answer: %v", m.term.calls)
	}
}

func TestUpFirstRunDryRunShowsTrust(t *testing.T) {
	m := newUpMachine(t)
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--dry-run"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "trust: trusted") {
		t.Errorf("trusted root: exit %d, stdout %q", code, out.String())
	}
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	swap(t, &upWorkDir, func() (string, error) { return other, nil })
	out.Reset()
	if code := run([]string{"up", "--dry-run"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "trust: not trusted by Claude Code: run claude in "+other) {
		t.Errorf("untrusted root: exit %d, stdout %q", code, out.String())
	}
	if len(m.term.calls) != 0 {
		t.Errorf("agtermctl %v", m.term.calls)
	}
}

func TestAttachHint(t *testing.T) {
	for _, tc := range []struct {
		l    launch.Launcher
		want string
	}{
		{launch.Tmux{}, "attach: tmux attach -t =proj\n"},
		{launch.Tmux{Inside: true}, "switch: tmux switch-client -t =proj\n"},
		{launch.Agterm{}, ""},
	} {
		var b bytes.Buffer
		attachHint(&b, tc.l, "proj", 1)
		if b.String() != tc.want {
			t.Errorf("%T inside %v: %q, want %q", tc.l, tc.l, b.String(), tc.want)
		}
	}
}

func TestUpNotesInPlan(t *testing.T) {
	// A .claude.json that does not parse reads as untrusting, with a note;
	// gh not signed in and a missing sessions folder are noted too.
	m := newUpMachine(t)
	m.project(t)
	if err := os.Remove(filepath.Join(m.claude, "sessions")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.claude, ".claude.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	swap(t, &upGhNote, func() string { return "gh not signed in (gh auth status failed): merged workers found by git only" })
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--dry-run"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{"note: Claude Code's .claude.json not read, every folder counted as not trusted", "note: gh not signed in", "note: Claude Code's sessions folder is missing", "not trusted"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, out.String())
		}
	}
}

// The lines that say where the project's sessions are: under tmux its
// workspace (its tmux session), as before; under agterm nothing (a tab stays where it is, new ones open
// after qm's own).
func TestWhereTheProjectIs(t *testing.T) {
	if got := inWorkspace(launch.Tmux{}, "proj"); got != " in workspace proj" {
		t.Errorf("tmux: %q", got)
	}
	for _, l := range []launch.Launcher{launch.Agterm{}, nil} {
		if got := inWorkspace(l, "proj"); got != "" {
			t.Errorf("%T: %q", l, got)
		}
	}
}
