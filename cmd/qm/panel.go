package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/panel"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

const panelUsage = `usage:
  qm panel [--off]

Dock a page at the bottom of agterm's sidebar, in every open window: the number
of questions that wait for you, then every project qm runs on this machine with
its unfinished workers (state, model, effort, share of the compact window in
use). A click on a line selects that session. It needs agterm 0.48 or later.

It replaces another page docked there. qm keeps it up to date; agterm brings it
back with its window. For one project's questions as a floating page, see
qm questions --panel.

  --off  close the panel in every window that shows it; another page docked
         there is left alone
`

func init() {
	commands["panel"] = command{summary: "dock the questions and every project's workers in agterm's sidebar", run: runPanel}
}

func runPanel(args []string, stdout, stderr io.Writer) int {
	if isHelp(args) {
		_, _ = fmt.Fprint(stdout, panelUsage)
		return 0
	}
	if slices.Equal(args, []string{dockRefresh}) {
		return runDockRefresh(stderr)
	}
	switch err := dockMain(args, stdout); {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		printErr(stderr, "qm panel", err)
		_, _ = fmt.Fprint(stderr, panelUsage)
		return 2
	default:
		printErr(stderr, "qm panel", err)
		return 1
	}
}

const (
	// dockHeight is the height asked for a new panel, in points; agterm cuts
	// it where the session list would get too short.
	dockHeight = 420
	// dockRefresh is the argument of qm panel that qm alone gives (startDock).
	dockRefresh = "refresh"
	// dockGap is the least time between two looks, whoever asks: each
	// project's watch passes every few seconds, and one of them is enough.
	dockGap = 15 * time.Second
	// dockHold is how long a page stands before a changed one replaces it:
	// shares move with every answer of a worker, and each reload draws the
	// page again under the owner's pointer.
	dockHold = 30 * time.Second
	// dockFresh is how long an unchanged page stands, so that the time it
	// shows says that qm still looks.
	dockFresh = 5 * time.Minute
	// dockStart bounds the start of a refresher, a matter of milliseconds.
	dockStart = 500 * time.Millisecond
)

// dockTimeout is the refresher's end. qm panel itself has twice that, since a
// refresher may hold the lock.
var dockTimeout = 8 * time.Second

// dockPaths are the panel's page, alone in its folder, and the lock file
// beside that folder, whose time is that of the last look. Nothing is made.
func dockPaths() (page, lock string, err error) {
	state, err := paths.StateDir()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(state, "panel")
	return filepath.Join(dir, pageDirName, "panel.html"), filepath.Join(dir, ".lock"), nil
}

// ensureDockDirs makes the folders of page (mode 0700); one that is a link is
// refused.
func ensureDockDirs(page string) error {
	folder := filepath.Dir(page)
	dir := filepath.Dir(folder)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	for _, d := range []string{dir, folder} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		fi, err := os.Lstat(d)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a folder (a link?)", d)
		}
	}
	return nil
}

func dockMain(args []string, stdout io.Writer) error {
	var off bool
	fl := flag.NewFlagSet("qm panel", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	fl.BoolVar(&off, "off", false, "")
	if err := fl.Parse(args); err != nil || fl.NArg() != 0 {
		return fmt.Errorf("%w: qm panel takes only --off", errUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*dockTimeout)
	defer cancel()
	do, what := openDock, "shown"
	if off {
		do, what = closeDock, "closed"
	}
	n, err := do(ctx)
	if n > 0 || err == nil {
		printLine(stdout, "panel %s in %d window(s)", what, n)
	}
	if err != nil && ctx.Err() != nil {
		return errors.New("not done in time: agterm or the reading of the workers was slow")
	}
	return err
}

// closeDock closes the panel in each window that shows it.
func closeDock(ctx context.Context) (closed int, err error) {
	page, _, err := dockPaths()
	if err != nil {
		return 0, err
	}
	a := pageCtl()
	err = a.EachSidebar(ctx, page, func(ctx context.Context, w string, ours bool) error {
		if !ours {
			return nil
		}
		err := a.CloseSidebarPanel(ctx, w)
		if err == nil {
			closed++
		}
		return err
	})
	return closed, err
}

// openDock writes the page and shows it in every open window, in the place of
// another page docked there. A window that shows it already keeps its panel,
// and so its height: it is reloaded, and unfolded.
func openDock(ctx context.Context) (shown int, err error) {
	page, lock, err := dockPaths()
	if err != nil {
		return 0, err
	}
	if err := ensureDockDirs(page); err != nil {
		return 0, err
	}
	unlock, err := questions.LockFile(ctx, lock)
	if err != nil {
		return 0, err
	}
	defer unlock()
	a := pageCtl()
	view, err := a.Sidebar(ctx)
	if err != nil {
		return 0, err
	}
	b, err := renderDock(ctx, view)
	if err != nil {
		return 0, err
	}
	if err := writeDock(page, b); err != nil {
		return 0, err
	}
	err = a.EachSidebar(ctx, page, func(ctx context.Context, w string, ours bool) error {
		var err error
		if !ours {
			err = a.OpenSidebarPanel(ctx, page, dockHeight, w)
		} else if err = a.ReloadSidebarPanel(ctx, w); err == nil {
			err = a.ExpandSidebarPanel(ctx, w)
		}
		if err == nil {
			shown++
		}
		return err
	})
	return shown, err
}

// keepDock starts the refresher after a command that changed what the panel
// shows, or at a pass of qm watch. Nothing of its look is waited for, and a
// start that fails or hangs is left behind.
func keepDock() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		startDock()
	}()
	select {
	case <-done:
	case <-time.After(dockStart):
	}
}

// dockLstat reads what a look asks of the panel's files; tests replace it.
var dockLstat = os.Lstat

// startDock starts the refresher, qm panel refresh, in a session of its own
// and with no output; tests replace it. It reads nothing of the panel:
// whether a look is due is the refresher's to find, under its own deadline.
var startDock = startDockRefresher

func startDockRefresher() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "panel", dockRefresh)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// dockKill ends the process group of the caller; tests replace it.
var dockKill = func() { _ = syscall.Kill(0, syscall.SIGKILL) }

// runDockRefresh is the refresher. Started by startDock it leads a session of
// its own, so its process group holds only itself and what it started: the
// group is killed when the look is done, and at dockTimeout at the latest, so
// nothing of it lasts longer, whatever it waits for. Leading a group alone is
// no such proof (run by hand in a pipeline it shares one with other
// commands): then nothing is signalled, and what it started ends by its
// context.
func runDockRefresh(stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), dockTimeout)
	defer cancel()
	end := func() {}
	if sid, err := sessionOf(0); err == nil && sid == os.Getpid() {
		end = dockKill
		context.AfterFunc(ctx, end)
	}
	code := 0
	if err := refreshDock(ctx); err != nil {
		printErr(stderr, "qm panel", err)
		code = 1
	}
	end() // the signal takes this process too
	return code
}

// refreshDock is one look: it writes the page again and has each window that
// shows it load it, when what the page says changed and it stood for
// dockHold, or when it stood for dockFresh. It opens no panel. While another
// look runs, or when one was made within dockGap, it does nothing. A window
// that misses a reload gets the next one.
func refreshDock(ctx context.Context) error {
	page, lock, err := dockPaths()
	if err != nil {
		return err
	}
	if !dockDue(page, lock) {
		return nil // nor is a lock file made where qm panel was never run
	}
	now, cancel := context.WithCancel(ctx)
	cancel() // the lock is tried once
	unlock, err := questions.LockFile(now, lock)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	if !dockDue(page, lock) {
		return nil // another look ended since
	}
	// Before the look, so that one that fails is not repeated at once.
	if err := os.Chtimes(lock, time.Now(), time.Now()); err != nil {
		return err
	}
	a := pageCtl()
	view, err := a.Sidebar(ctx)
	if err != nil || !view.Shows(page) {
		return err
	}
	b, err := renderDock(ctx, view)
	if err != nil {
		return err // the page stays, with the time it was written
	}
	old, err := os.ReadFile(page)
	if err != nil {
		return err
	}
	hold := dockFresh
	if !bytes.Equal(panel.Undated(old), panel.Undated(b)) {
		hold = dockHold
	}
	if dockYoung(page, hold) {
		return nil
	}
	if err := writeDock(page, b); err != nil {
		return err
	}
	return a.EachSidebar(ctx, page, func(ctx context.Context, w string, ours bool) error {
		if !ours {
			return nil
		}
		return a.ReloadSidebarPanel(ctx, w)
	})
}

// dockDue says whether a look is due: qm panel was run once, and the last
// look is dockGap old.
func dockDue(page, lock string) bool {
	fi, err := dockLstat(page)
	return err == nil && fi.Mode().IsRegular() && !dockYoung(lock, dockGap)
}

// dockYoung says whether file was written less than d ago.
func dockYoung(file string, d time.Duration) bool {
	fi, err := dockLstat(file)
	if err != nil {
		return false
	}
	age := time.Since(fi.ModTime())
	return age >= 0 && age < d
}

// writeDock writes the page, staged outside its folder, which only ever holds
// the page.
func writeDock(page string, b []byte) error {
	folder := filepath.Dir(page)
	return writeAtomic(filepath.Dir(folder), folder, filepath.Base(page), b)
}

// renderDock is the page of what runs now: the projects whose coordinator
// runs, their questions and their unfinished workers, each worker in the
// state qm watch gives it. What cannot be read is left out and counted. A
// process list that cannot be read is an error: it would say that nothing
// runs.
func renderDock(ctx context.Context, view launch.SidebarView) ([]byte, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	silent, err := cfg.SilentThreshold()
	if err != nil {
		return nil, err
	}
	waiting, err := cfg.WaitingThreshold()
	if err != nil {
		return nil, err
	}
	projects, badProjects, err := up.AllReadable(ctx)
	if err != nil {
		return nil, err
	}
	starting, badStarting, err := spawn.ReadableStarting()
	if err != nil {
		return nil, err
	}
	recs, badRecs, err := declog.ReadCounted(time.Time{})
	if err != nil {
		badRecs++ // the page shows what was read, and says that not all was
	}
	workers := up.IndexWorkers(addStopped(recs, starting))
	m, err := readMachine(ctx, silent, waiting)
	if err = cmp.Or(err, m.Detect); err != nil {
		return nil, err
	}
	d := panel.Data{Written: time.Now(), Unreadable: len(badProjects) + len(badStarting) + badRecs}
	blockingRow := false
	for _, p := range projects {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, runs := m.Live[p.Coordinator.ID]; !runs || p.Coordinator.ID == "" {
			continue
		}
		// No handoff folder: the page shows no note, and without one no file
		// is looked at for a finished worker.
		recs := workers.Of(p)
		cands, err := watch.Workers(p, recs, "")
		if err != nil {
			d.Unreadable++
			continue
		}
		d.Projects = append(d.Projects, dockProject(p, workerRows(p, recs, cands, m), up.Prefixes(cfg, p), view))
		qs, bad := questions.List(p.ID)
		d.Unreadable += len(bad)
		open, blocking := 0, 0
		for _, q := range qs {
			switch {
			case q.InDiscussion():
				d.Discussing++
			case q.Waiting():
				open++
				if q.Blocking {
					blocking++
				}
			}
		}
		d.Open += open
		d.Blocking += blocking
		// A click goes to a project where a question blocks, else to the
		// first with a question.
		if open > 0 && (d.QuestionsRow == "" || blocking > 0 && !blockingRow) {
			if qdir, err := questions.Dir(p.ID); err == nil {
				if row := view.PageRow(filepath.Join(qdir, pageDirName, pageFileName)); row != "" {
					d.QuestionsRow, blockingRow = row, blocking > 0
				}
			}
		}
	}
	return panel.Render(d)
}

// dockProject is project p with its workers rows: those that need a look
// first, then the fuller ones. A tab that view does not have is left out.
func dockProject(p up.Project, rows []watch.Row, prefixes []string, view launch.SidebarView) panel.Project {
	out := panel.Project{Name: cmp.Or(p.Workspace, filepath.Base(p.Root)), Tab: view.Session(coordinatorTab(p)), Prefixes: prefixes}
	for _, r := range rows {
		w := panel.Worker{Name: r.Name, Tab: view.Session(r.Tab.ID), State: r.State, Share: panel.Unknown}
		w.Model, w.Effort, _ = strings.Cut(r.Model, "/")
		if r.Window > 0 && r.Context > 0 {
			w.Share = r.Context * 100 / r.Window
		}
		out.Workers = append(out.Workers, w)
	}
	rank := func(s watch.State) int {
		return slices.Index([]watch.State{watch.Gone, watch.Stopped, watch.Silent, watch.LongWait, watch.Waiting, watch.Working}, s)
	}
	slices.SortStableFunc(out.Workers, func(a, b panel.Worker) int {
		return cmp.Or(cmp.Compare(rank(a.State), rank(b.State)), cmp.Compare(b.Share, a.Share), cmp.Compare(a.Name, b.Name))
	})
	return out
}
