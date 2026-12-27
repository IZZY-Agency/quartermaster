package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/outcomes"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

const upUsage = `usage:
  qm up [--yes] [--dry-run] [--full] [--all] [--launcher agterm|tmux] [--here | --new-tab] [--adopt | --adopt-coordinator ID | --new] [-- CLAUDE ARGS]
  qm up done [--keep-open] NAME
  qm up handoff
  qm up note [--notify]

  done NAME  mark the worker NAME finished: qm up never restores it, and
             close its terminal session when that still runs the worker or
             an idle shell (as qm finish does). A worker at work (working,
             or waiting for a background task or a wakeup) is marked and
             its tab left open. --keep-open marks only
  handoff    print the coordinator's handoff note path (and create its
             folder), for a coordinator qm up adopted: it has no QM_HANDOFF
             until its next restart; it answers that coordinator only
  note       list, from any folder, the projects whose sessions ended with no
             qm down, and the line that restores each; start nothing. With
             --notify, send their names as one agterm notification, once no
             session is starting any more, and bring the Questions rows up to date
             and make the missing ones (qm questions rows; for an agterm
             app.launched hook)
  --adopt    first run: adopt the live Claude sessions in the project's
             folders without asking; the coordinator is the session running
             qm up, else the one session in the project root that no worker
             Record names. On a project with state: adopt running sessions
             it does not hold as workers (it asks which; with --yes or no
             terminal only the ones a worker Record names), restart nothing.
             In agterm a tab adopted stays in its workspace (found by its id,
             never moved); in tmux the coordinator's tmux session is the
             project's
  --adopt-coordinator ID
             first run: adopt the session with this id (or a unique prefix)
             as the coordinator; implies --adopt
  --new      first run: start a new coordinator beside the live sessions and
             adopt nothing
  --here     start the coordinator in this tab, once the workers are started
             and the state saved: qm is replaced by it, and qm down closes
             this tab last. Needs a terminal; only when a coordinator starts
             (a first run, or a restore that resumes or restarts it). The
             config's up.coordinator_tab "here" does the same. Under agterm
             the tab stays in the workspace it is in
  --new-tab  start the coordinator in a new tab (the default), whatever the
             config says
  --all      list the finished workers in the plan too; without it the plan
             counts them in one line and does not list them
  --         what follows is the coordinator's claude arguments, replacing the
             saved ones (leave it out to keep them); qm up sets --resume,
             --continue, --session-id, --name and --print itself, so they are
             refused

Under agterm a project has no workspace of its own: qm up never moves a tab
or creates a workspace. New tabs (the coordinator's, the workers') open right
after the tab qm up runs in, and a recorded tab is found by its id in every
workspace of every window. Under tmux the project is a tmux session.
`

func init() {
	commands["up"] = command{"start this folder's project, or restore its coordinator and workers: qm up [--yes] [--dry-run] [--full]", runUp}
}

// The machine, as qm up reads it; tests replace these.
var (
	// upPick picks the launcher for a choice (agterm, tmux, auto).
	upPick = func(choice string) (launch.Launcher, error) {
		return launch.PickUp(choice, os.Getenv, agtermRunning, func(bin string) bool {
			_, err := exec.LookPath(bin)
			return err == nil
		})
	}
	upProcs = claudecode.Procs
	// upProcsCtx lists the processes for a detection, ps stopped at its
	// deadline.
	upProcsCtx              = claudecode.ProcsCtx
	upRun      up.DirRunner = up.ExecDir
	// upTerminal says whether stdin is a terminal, where qm up can ask.
	upTerminal = func() bool {
		return isTTY(os.Stdin.Fd())
	}
	upStdin io.Reader = os.Stdin
	// upForeground says whether qm is the foreground job of stdin's terminal:
	// a background one passes upTerminal and cannot read an answer.
	upForeground = func() bool {
		return isForeground(os.Stdin.Fd())
	}
	// upGhNote says why gh cannot tell merged workers ("" when it can):
	// missing, or not signed in.
	upGhNote  = ghNote
	upWorkDir = os.Getwd
	// upAgtermPin pins an agterm session again when the launcher picked
	// this run is not agterm (a live session's recorded ref still is).
	upAgtermPin = launch.Agterm{Bin: "agtermctl", Run: launch.Exec}.Pin
	// upTmuxWindow is the tmux window holding pane (TMUX_PANE).
	// upAgtermCtl and upTmuxCtl list and pin terminal sessions for an
	// adoption, whatever launcher was picked.
	upAgtermCtl = launch.Agterm{Bin: "agtermctl", Run: launch.Exec}
	upTmuxCtl   = launch.Tmux{Bin: "tmux", Run: launch.Exec}
	// upPaneRuns says whether tmux target's pane runs process pid in its
	// foreground: the pane's tty is pid's, and pid's process group is that
	// tty's foreground group (a job started there, or pid suspended, is not).
	upPaneRuns = func(ctx context.Context, target string, pid int) (bool, error) {
		t := upTmuxCtl
		pane, err := t.PaneTTY(ctx, target)
		if err != nil {
			return false, err
		}
		tty, fg, err := upForegroundOf(ctx, pid)
		if err != nil {
			return false, err
		}
		return fg && tty != "" && pane == tty, nil
	}
	// upForegroundOf reads a process's terminal and whether the process is in
	// its foreground.
	upForegroundOf = claudecode.ForegroundOf
	// upTermOf reads a process's terminal session from its environment.
	upTermOf = claudecode.TermEnvOfCtx
	// upSelfPID is the process qm up looks for its own claude session from:
	// CLAUDE_PID when it names a claude process, else qm's parent.
	upSelfPID = func(procs []claudecode.Proc) int {
		if pid, err := strconv.Atoi(os.Getenv("CLAUDE_PID")); err == nil && pid > 0 {
			for _, p := range procs {
				if _, ok := claudecode.IsClaude(p.Cmd); ok && p.PID == pid {
					return pid
				}
			}
		}
		return os.Getppid()
	}
	// upSleep waits between the checks that claude started in a reused tab.
	upSleep = time.Sleep
	// upHereTerminal says whether standard input and output are both a
	// terminal, which a coordinator started in this tab needs.
	upHereTerminal = func() bool {
		return isTTY(os.Stdin.Fd()) && isTTY(os.Stdout.Fd())
	}
	// upExec replaces qm with the coordinator's launch script: no process of
	// qm is left behind.
	upExec = func(script string) error {
		return syscall.Exec("/bin/sh", []string{"/bin/sh", script}, os.Environ())
	}
	// upEnv reads qm up's environment (AGTERM_SESSION_ID, TMUX_PANE).
	upEnv = os.Getenv
	// upArgv is qm's own command line, which the tab qm up runs in shows
	// as its foreground.
	upArgv       = os.Args
	upTmuxWindow = func(pane string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return upTmuxCtl.WindowOf(ctx, pane)
	}
)

// ghNote is the plan's note when gh cannot read pull requests: gh is
// missing, or gh auth status fails (not signed in, or GitHub unreachable).
func ghNote() string {
	if _, err := exec.LookPath("gh"); err != nil {
		return "gh missing: merged workers found by git only"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := launch.Exec(ctx, "gh", "auth", "status", "--hostname", "github.com"); err != nil {
		return "gh not signed in (gh auth status failed): merged workers found by git only"
	}
	return ""
}

// agtermRunning says whether agterm answers agtermctl tree --json: the app
// runs, though qm was started from another terminal.
func agtermRunning() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := launch.Exec(ctx, "agtermctl", "tree", "--json")
	return err == nil
}

// upOptions are qm up's flags and the coordinator arguments after "--".
type upOptions struct {
	yes, dryRun, full, all bool
	launcher               string
	// adopt, adoptCoordinator and newRun are the first-run choices:
	// adopt without asking (the coordinator given or found), or start a
	// new coordinator and adopt nothing.
	adopt, newRun    bool
	adoptCoordinator string
	// coordinatorGiven says --adopt-coordinator was on the command line,
	// whatever its value: it is a first-run flag.
	coordinatorGiven bool
	claudeArgs       []string
	argsGiven        bool
	// hereFlag and newTab are --here and --new-tab. here says the
	// coordinator starts in this tab (the flags, else the config); hereGiven
	// says --here asked for it, so a run that cannot is a usage error, not a
	// fallback. hereNote says why the config's "here" fell back to a new tab.
	hereFlag, newTab, here, hereGiven bool
	hereNote                          string
	// pending is the coordinator to run in place of qm once the run is done
	// and its locks released (an empty script for none).
	pending *upPending
	// cfg is the run's config.
	cfg config.Config
}

// upPending is a coordinator prepared to start in this tab: its launch
// script, and the project root, session id and terminal session recorded for
// it, which a failed exec takes back.
type upPending struct {
	script, root, sessionID string
	ref                     launch.SessionRef
}

// runUp runs qm up and its subcommands. Exit 0 when done or nothing to do; 1 on a
// failure, no launcher, or no terminal to ask in without --yes; 2 on bad
// input.
func runUp(args []string, stdout, stderr io.Writer) int {
	if isHelp(args) {
		_, _ = fmt.Fprint(stdout, upUsage)
		return 0
	}
	defer stopOnSilentTmux("qm up", stderr)()
	var err error
	switch {
	case len(args) > 0 && args[0] == "done":
		err = upDone(args[1:], stdout, stderr)
	case len(args) > 0 && args[0] == "handoff":
		err = upHandoff(args[1:], stdout)
	case len(args) > 0 && args[0] == "note":
		err = upNote(args[1:], stdout, stderr)
	default:
		err = upRunMain(args, stdout, stderr)
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage), errors.Is(err, up.ErrInput):
		printErr(stderr, "qm up", err)
		_, _ = fmt.Fprint(stderr, upUsage)
		return 2
	case errors.Is(err, errQuiet):
		return 1
	default:
		printErr(stderr, "qm up", err)
		return 1
	}
}

// errQuiet is a failure already reported to the user.
var errQuiet = errors.New("failed")

func parseUp(args []string, stderr io.Writer) (upOptions, error) {
	var o upOptions
	flags := args
	for i, a := range args {
		if a == "--" {
			flags, o.claudeArgs, o.argsGiven = args[:i], args[i+1:], true
			break
		}
	}
	fs := flag.NewFlagSet("qm up", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&o.yes, "yes", false, "start without asking")
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the plan; change nothing")
	fs.BoolVar(&o.full, "full", false, "resume every unfinished session in full; start none fresh")
	fs.BoolVar(&o.all, "all", false, "list the finished workers in the plan too")
	fs.StringVar(&o.launcher, "launcher", "", "agterm or tmux (default: the config's launcher)")
	fs.BoolVar(&o.adopt, "adopt", false, "adopt the running sessions as the project's first run does, without asking; on a project with state, adopt workers only (asks which)")
	fs.StringVar(&o.adoptCoordinator, "adopt-coordinator", "", "first run: adopt the session with this id (or unique prefix) as the coordinator; implies --adopt")
	fs.BoolVar(&o.newRun, "new", false, "first run: start a new coordinator and adopt nothing")
	fs.BoolVar(&o.hereFlag, "here", false, "start the coordinator in this tab, after the workers")
	fs.BoolVar(&o.newTab, "new-tab", false, "start the coordinator in a new tab (the default)")
	if err := parseFlags(fs, flags); err != nil {
		return o, err
	}
	fs.Visit(func(f *flag.Flag) { o.coordinatorGiven = o.coordinatorGiven || f.Name == "adopt-coordinator" })
	if o.coordinatorGiven && o.adoptCoordinator == "" {
		return o, fmt.Errorf("%w: --adopt-coordinator takes a session id (or a unique prefix), and got none", errUsage)
	}
	if o.adoptCoordinator != "" {
		o.adopt = true
	}
	if o.newRun && o.adopt {
		return o, fmt.Errorf("%w: --new starts a new coordinator; it does not go with --adopt or --adopt-coordinator", errUsage)
	}
	if o.hereFlag && o.newTab {
		return o, fmt.Errorf("%w: --here and --new-tab are opposites; give one", errUsage)
	}
	if o.hereFlag && o.adopt {
		return o, fmt.Errorf("%w: --here starts a coordinator in this tab; --adopt and --adopt-coordinator start none", errUsage)
	}
	if o.launcher != "" && o.launcher != "agterm" && o.launcher != "tmux" {
		return o, fmt.Errorf("%w: --launcher %q is not agterm or tmux", errUsage, o.launcher)
	}
	return o, up.CheckClaudeArgs(o.claudeArgs)
}

// setPending leaves the coordinator of out, prepared in project root, to
// run in place of qm once the run is done.
func (o upOptions) setPending(root string, out up.Outcome) {
	if o.pending == nil {
		return
	}
	sid := out.Step.SessionID
	if out.NewSessionID != "" {
		sid = out.NewSessionID
	}
	*o.pending = upPending{script: out.Script, root: root, sessionID: sid, ref: out.Ref}
}

// upRunMain runs qm up; when the run leaves a coordinator to start in this
// tab (o.pending), qm is replaced by its script once the run is done and its
// locks released, and nothing more is printed.
func upRunMain(args []string, stdout, stderr io.Writer) error {
	o, err := parseUp(args, stderr)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if err := upResolveHere(&o, cfg); err != nil {
		return err
	}
	o.pending, o.cfg = new(upPending), cfg
	err = upRunLocked(o, cfg, stdout, stderr)
	// Before a coordinator takes this process's place below.
	if !o.dryRun {
		printNotes(stdout, listNoteHere())
	}
	pd := *o.pending
	if pd.script == "" {
		if err == nil && !o.dryRun {
			keepDock()
		}
		return err
	}
	// No look at the sidebar panel here: the coordinator does not run yet.
	if err := upExec(pd.script); err != nil {
		msg := fmt.Sprintf("the coordinator was not started in this tab: %v; run: %s", err, launch.Command(pd.script))
		if ferr := forgetHere(pd); ferr != nil {
			msg += fmt.Sprintf("; its tab (%s %s) is still recorded (%v): qm down may close it", pd.ref.Launcher, pd.ref.ID, ferr)
		}
		return errors.New(msg)
	}
	return nil
}

// listNoteHere is listNote for the project of the folder qm up runs in; a
// folder with none has no list, and why it was not found is qm up's to say.
func listNoteHere() []string {
	wd, err := upWorkDir()
	if err != nil {
		return nil
	}
	root, err := up.Root(wd)
	if err != nil {
		return nil
	}
	return listNote(up.ProjectID(root))
}

// forgetHere takes back the terminal session recorded for a coordinator
// whose exec failed, so qm down never closes a tab that never ran it. It
// changes the saved state only while it still records that session there.
func forgetHere(pd upPending) error {
	if pd.ref.ID == "" {
		return nil
	}
	unlock, err := up.Lock(up.ProjectID(pd.root))
	if err != nil {
		return err
	}
	defer unlock()
	p, ok, err := up.Load(pd.root)
	if err != nil || !ok {
		return err
	}
	if ref, ok := p.Sessions[pd.sessionID]; ok && ref.Launcher == pd.ref.Launcher && ref.ID == pd.ref.ID {
		delete(p.Sessions, pd.sessionID)
		if err := up.Save(p); err != nil {
			return err
		}
		clearTabs(pd.ref)
	}
	return nil
}

// upResolveHere sets o.here from --here, --new-tab and the config's
// up.coordinator_tab (the flags win). The tab must be a terminal: without
// one, --here is a usage error and the config's "here" falls back to a new
// tab with a note.
func upResolveHere(o *upOptions, cfg config.Config) error {
	tab, err := cfg.CoordinatorTab()
	if err != nil {
		return err
	}
	switch {
	case o.hereFlag:
		o.here, o.hereGiven = true, true
	case o.newTab:
		o.here = false
	default:
		o.here = tab == "here" && !o.adopt
	}
	if o.here && !upHereTerminal() {
		if o.hereGiven {
			return fmt.Errorf("%w: --here needs a terminal on standard input and output, to start the coordinator in", errUsage)
		}
		o.here = false
		o.hereNote = "up.coordinator_tab is here, but standard input or output is not a terminal: the coordinator starts in a new tab"
	}
	return nil
}

// upRunLocked is qm up's run under the project's lock, released when it
// returns.
func upRunLocked(o upOptions, cfg config.Config, stdout, stderr io.Writer) error {
	running, exe, err := paths.Executable()
	if err != nil {
		return err
	}
	wd, err := upWorkDir()
	if err != nil {
		return err
	}
	root, err := up.Root(wd)
	if err != nil {
		return err
	}
	if !o.dryRun {
		unlock, err := up.Lock(up.ProjectID(root))
		if err != nil {
			return err
		}
		defer unlock()
	}
	p, found, err := up.Load(root)
	if err != nil {
		return err
	}
	spawnsOK := true
	if !o.dryRun {
		if spawnsOK, err = recoverSpawns(up.ProjectID(root), stdout, stderr); err != nil {
			return err
		}
	}
	recs, err := readUpRecords(stdout)
	if err != nil {
		return err
	}
	choice := o.launcher
	if choice == "" {
		choice = cfg.Launcher
	}
	if found && (o.coordinatorGiven || o.newRun) {
		return fmt.Errorf("%w: --adopt-coordinator and --new are for a project's first run; %s has state already", errUsage, root)
	}
	if found && o.adopt {
		// Workers only: nothing is started, so no launcher is picked. --here
		// with --adopt is refused when parsed.
		if o.argsGiven || o.full {
			return fmt.Errorf("%w: on a project with state, --adopt adopts workers only: it does not go with --full or coordinator arguments after --", errUsage)
		}
		if !o.dryRun {
			if err := upRenameLabel(&p, nil, recs, stdout); err != nil {
				return err
			}
		}
		return spawnsResult(upAdoptLater(&p, recs, o, upDeps(nil, running, exe, cfg), stdout, stderr), spawnsOK)
	}
	l, pickErr := upPick(choice)
	if pickErr != nil && !errors.Is(pickErr, launch.ErrNoLauncher) {
		return fmt.Errorf("%w: %v", errUsage, pickErr)
	}
	d := upDeps(l, running, exe, cfg)
	if o.here {
		here := upHere(l)
		d.Here = here.Resolve
		// The coordinator starts in this terminal, whatever launcher opens the
		// workers' tabs.
		d.IgnoreShells = here.Kind() == "agterm" && cfg.UpIgnoreShells()
	}
	if !found {
		return spawnsResult(upFirstRun(root, recs, o, d, stdout, stderr), spawnsOK)
	}
	if o.dryRun {
		return upRestore(&p, recs, o, d, pickErr, stdout, stderr)
	}
	if len(p.Starting) > 0 {
		// A reserved session that may be running is not decided on.
		if _, err := upLive(); err != nil {
			return fmt.Errorf("%w; nothing started (an earlier qm up stopped while starting a session, which may be running)", err)
		}
	}
	// What a qm up that stopped in the middle of a start left reserved. What
	// could not be recovered does not stop the restore, but fails the run.
	recs, recovered, recErr := up.RecoverStarts(&p, recs, d)
	printNotes(stdout, recovered)
	if recErr != nil {
		printErr(stderr, "qm up", recErr)
	}
	if err := upRenameLabel(&p, l, recs, stdout); err != nil {
		return err
	}
	if err := upRestore(&p, recs, o, d, pickErr, stdout, stderr); err != nil {
		return err
	}
	return spawnsResult(nil, spawnsOK && recErr == nil)
}

// upLog appends to the decision log; tests replace it.
var upLog = declog.Append

// upDeps wires the launcher l (nil: none) and the real machine into up.Deps.
func upDeps(l launch.Launcher, running, exe string, cfg config.Config) up.Deps {
	d := up.Deps{
		Launcher: l, Exe: exe, Running: running, Coordinator: cfg.Up.ClaudeArgs, Log: upLog,
		MCPRestore: func(prof route.Profile, cwd string) (route.Profile, string) {
			return spawn.RestoreMCP(cfg, prof, cwd)
		},
		WorkersQuiet: cfg.WorkerQuiet(),
		Now:          func() time.Time { return time.Now().UTC() },
		Self:         selfSessions(),
		Pin:          upAgtermPin,
		Trusted:      trusted,
		Run:          upRun,
		Live:         upLive,
		Sleep:        upSleep,
		// A worker's permission is capped at the running coordinator's own
		// flags, read off its process right before the worker starts.
		CoordinatorArgs: upCoordinatorArgs,
	}
	d = withModel(d, cfg)
	if l == nil {
		return d
	}
	_, inAgterm := l.(launch.Agterm)
	d.IgnoreShells = inAgterm && cfg.UpIgnoreShells()
	d.Lister, _ = l.(launch.Lister)
	d.Closer, _ = l.(launch.Closer)
	// The pin follows the recorded ref's launcher (Apply pins agterm refs
	// only), whatever was picked; a picked agterm's own runner is preferred.
	if a, ok := l.(launch.Agterm); ok {
		d.Pin = a.Pin
	}
	return d
}

// upHere is the tab qm up runs in, as a coordinator started in it records
// it: the launcher picked (l, nil for none) settles agterm or tmux when both
// are in the environment.
func upHere(l launch.Launcher) up.HereTerm {
	a, t := upAgtermCtl, upTmuxCtl
	prefer := ""
	switch l.(type) {
	case launch.Agterm:
		prefer = "agterm"
	case launch.Tmux:
		prefer = "tmux"
	}
	ad := upAdoptDeps(up.Deps{}, "")
	return up.HereTerm{
		AgtermSession: upEnv("AGTERM_SESSION_ID"), TmuxPane: upEnv("TMUX_PANE"), Prefer: prefer,
		Argv:       strings.Join(upArgv, " "),
		Cwd:        upHereCwd(),
		Workspaces: a.AllWorkspaces, Pin: a.Pin,
		PaneOf: t.PaneOf, WindowPanes: ad.WindowPanes,
		// The pane's foreground is qm itself: its tty is qm's and qm's
		// process group is the tty's foreground group.
		PaneRuns: func(ctx context.Context, pane string) (bool, error) {
			return upPaneRuns(ctx, pane, os.Getpid())
		},
		RenameWindow: t.RenameWindow,
		All:          up.All,
		Records:      func() ([]route.Record, error) { return readUpRecords(io.Discard) },
	}
}

// upHereCwd is qm's working folder ("" when unread).
func upHereCwd() string {
	wd, err := upWorkDir()
	if err != nil {
		return ""
	}
	return wd
}

// whereLine says where the coordinator starts: in this tab or a new one.
func whereLine(o upOptions, would bool) string {
	verb := "will start"
	if would {
		verb = "would start"
	}
	if o.here {
		return "the coordinator " + verb + " in this tab, once the rest is done"
	}
	return "the coordinator " + verb + " in a new tab"
}

// upRenameLabel renames, once, the label of agterm project p to its folder's
// name (up.RenameLabel), unless l, the launcher this run starts its sessions
// with (nil: none, as for an adoption), is tmux, where the workspace is the
// tmux session. Under agterm the label is the workers' name prefix: a
// project adopted into a workspace of another name took that name.
func upRenameLabel(p *up.Project, l launch.Launcher, recs []route.Record, stdout io.Writer) error {
	if _, tmux := l.(launch.Tmux); tmux {
		return nil
	}
	former, err := up.RenameLabel(p, up.RecordedTabs(*p, recs))
	if err != nil {
		return err
	}
	if former != "" {
		printLine(stdout, "project %s: the workers' names now start with %s, the project folder's name, not %s; a worker named before is still found by either name", p.ID, p.Workspace, former)
	}
	return nil
}

// inWorkspace is " in workspace WS" under tmux, where the project is the
// tmux session named by its workspace (the words qm always printed there);
// "" under agterm, where a project has no workspace of its own (a tab stays
// where it is, and new ones open after qm's own).
func inWorkspace(l launch.Launcher, ws string) string {
	if _, ok := l.(launch.Tmux); !ok {
		return ""
	}
	return " in workspace " + ws
}

// coordinatorHeld says the plan does not start the coordinator, since its
// recorded tab could not be checked (up.StalePlan.Held).
func coordinatorHeld(steps []up.Step, sp *up.StalePlan) bool {
	return sp != nil && slices.ContainsFunc(steps, func(s up.Step) bool {
		return s.Role == up.RoleCoordinator && sp.Held[s.SessionID] != nil
	})
}

// restoreWhere is whereLine for a restore: the coordinator's earlier tab
// when the plan reuses it, its launch line when there is no launcher, and
// that it is not started when the plan holds it.
func restoreWhere(o upOptions, steps []up.Step, sp *up.StalePlan, noLauncher bool) string {
	verb := "will start"
	if o.dryRun {
		verb = "would start"
	}
	switch {
	case o.here:
		return whereLine(o, o.dryRun)
	case noLauncher:
		return "the coordinator " + verb + " from its launch line, run in a terminal of your choice"
	case coordinatorHeld(steps, sp):
		return "the coordinator is not started: its recorded tab could not be checked"
	}
	if sp != nil {
		for _, s := range steps {
			if ref, ok := sp.Reuse[s.SessionID]; ok && s.Role == up.RoleCoordinator {
				return fmt.Sprintf("the coordinator %s in its earlier tab (%s %s), reused", verb, ref.Launcher, ref.ID)
			}
		}
	}
	return whereLine(o, o.dryRun)
}

// upLive reads the running Claude sessions now: Apply reads them again right
// before each start, and after typing into a reused tab. When they are not
// all known it returns those it read with a *claudecode.IncompleteError: a
// session it did not return may run, so nothing is started on its absence.
func upLive() (map[string]claudecode.LiveSession, error) {
	procs, err := upProcs()
	if err != nil {
		return nil, err
	}
	dir, err := paths.ClaudeDir()
	if err != nil {
		return nil, err
	}
	return claudecode.LiveComplete(context.Background(), dir, procs)
}

// upCoordinatorArgs reads the permission flags of running session id off
// its process (up.LiveArgs); live is false when it does not run. When it is
// not among the sessions read and they are not all known, it may run with
// flags weaker than the saved ones: that is an error.
func upCoordinatorArgs(id string) (args []string, live bool, err error) {
	procs, err := upProcs()
	if err != nil {
		return nil, false, err
	}
	dir, err := paths.ClaudeDir()
	if err != nil {
		return nil, false, err
	}
	sessions, err := claudecode.LiveComplete(context.Background(), dir, procs)
	if _, read := sessions[id]; err != nil && !read {
		return nil, false, err
	}
	return up.LiveArgs(id, sessions, procs)
}

// selfSessions are the terminal sessions qm up runs in, which stale-shell
// cleanup never closes: its agterm session and its tmux window.
func selfSessions() []string {
	var self []string
	if id := os.Getenv("AGTERM_SESSION_ID"); id != "" {
		self = append(self, id)
	}
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		if w, err := upTmuxWindow(pane); err == nil && w != "" {
			self = append(self, w)
		}
	}
	return self
}

// trusted reads Claude Code's trust of dir.
func trusted(dir string) (bool, error) {
	cj, err := paths.ClaudeJSON()
	if err != nil {
		return false, err
	}
	return claudecode.Trusted(cj, dir)
}

// trustOnce reads Claude Code's .claude.json once for a whole run
// (claudecode.ReadTrust retries a file caught mid-write). When it cannot be
// read, every folder reads as not trusted and note says why.
func trustOnce() (check func(dir string) (bool, error), note string) {
	cj, err := paths.ClaudeJSON()
	var t claudecode.Trust
	if err == nil {
		t, err = claudecode.ReadTrust(cj)
	}
	if err != nil {
		return func(string) (bool, error) { return false, nil }, "Claude Code's .claude.json not read, every folder counted as not trusted: " + err.Error()
	}
	// Check, not Trusted: git not answering is an error, which Gather does
	// not keep for the folder's next worker.
	return t.Check, ""
}

// upFirstRun starts a new project's coordinator (spec 5.4).
func upFirstRun(root string, recs []route.Record, o upOptions, d up.Deps, stdout, stderr io.Writer) error {
	all, err := up.All()
	if err != nil {
		return err
	}
	if name, proot, ok := up.WorkerOf(root, all, recs); ok {
		return fmt.Errorf("this is worker %s's worktree; run qm up in %s", name, proot)
	}
	if !o.newRun {
		det, claudeDir, err := upCandidates(root, all, recs)
		if err != nil {
			return err
		}
		if note := claudecode.SessionsNote(claudeDir); note != "" {
			// Detection is blind: a live coordinator may be running here.
			return fmt.Errorf("%s; qm up cannot see which sessions run in this project, so it adopts nothing and starts no coordinator; qm up --new starts a new coordinator", note)
		}
		if len(det.Candidates) > 0 {
			return upAdopt(root, all, det, claudeDir, o, d, stdout, stderr)
		}
		if o.adopt {
			return errors.New("no running session to adopt; qm up --new starts a new coordinator")
		}
	}
	return upStartFirst(root, o, d, stdout, stderr)
}

// upLinkedWorktree is the main worktree of the git repository when root is
// one of its linked worktrees ("" and false otherwise); tests replace it.
var upLinkedWorktree = func(root string) (string, bool) {
	main, isGit := claudecode.MainWorktree(root)
	if !isGit || main == "" {
		return "", false
	}
	real := func(dir string) string {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return r
		}
		return filepath.Clean(dir)
	}
	if real(main) == real(root) {
		return "", false
	}
	return main, true
}

// upStartFirst starts a new project's coordinator, adopting nothing.
func upStartFirst(root string, o upOptions, d up.Deps, stdout, stderr io.Writer) error {
	if o.hereNote != "" {
		printLine(stdout, "note: %s", o.hereNote)
	}
	args := o.claudeArgs
	if !o.argsGiven {
		args = d.Coordinator
	}
	model := up.FreshModel(args, d)
	if o.dryRun {
		_, tmux := d.Launcher.(launch.Tmux)
		where, line := "in a new tab", whereLine(o, true)
		if tmux {
			where = "in a new workspace"
		}
		switch {
		case o.here && tmux:
			where = "in the project's workspace (under tmux, this tab's tmux session)"
		case o.here:
			where = "in this tab, which stays in the workspace it is in"
		case d.Launcher == nil:
			line = "the coordinator would start from its launch line, run in a terminal of your choice"
		}
		_, err := fmt.Fprintf(stdout, "first run in %s: would start the coordinator %s, launcher %s, claude arguments %q\n%s\ntrust: %s\n", plain.Line(root), where, launcherNote(d.Launcher), args, line, plain.Line(trustLine(d.Trusted, root)))
		printModel(stdout, model, true)
		if err == nil {
			_, err = fmt.Fprintln(stdout, "(dry run: nothing started)")
		}
		return err
	}
	printModelNote(stdout, model)
	p, out, err := up.Start(context.Background(), root, o.claudeArgs, d)
	if err == nil {
		defer func() { printNotes(stdout, tintStarted(o.cfg, d.Launcher, []up.Outcome{out}, nil, p.Sessions)) }()
	}
	if err == nil && out.Here {
		warn(stderr, out)
		printLine(stdout, "project %s: starting coordinator %s in this tab (%s)%s%s", p.ID, out.Step.Name, hereRef(out.Ref), inWorkspace(d.Launcher, p.Workspace), modelSuffix(out.Model))
		o.setPending(p.Root, out)
		return nil
	}
	if errors.Is(err, launch.ErrNoLauncher) {
		warn(stderr, out)
		printModel(stdout, up.ModelChoice{Text: out.Model.Text}, false)
		_, _ = fmt.Fprintf(stdout, "no launcher (agterm or tmux) found: run this line in a terminal of your choice, then qm up again:\n%s\n", launch.Command(out.Script))
		return errQuiet
	}
	if err != nil {
		return err
	}
	warn(stderr, out)
	printLine(stdout, "project %s: started coordinator %s (%s %s)%s%s", p.ID, out.Step.Name, out.Ref.Launcher, out.Ref.ID, inWorkspace(d.Launcher, p.Workspace), modelSuffix(out.Model))
	attachHint(stdout, d.Launcher, p.Workspace, 1)
	return nil
}

// hereRef names the terminal session recorded for a coordinator started in
// this tab.
func hereRef(ref launch.SessionRef) string {
	if ref.ID == "" {
		return "no terminal session recorded"
	}
	return ref.Launcher + " " + ref.ID
}

// trustLine says whether Claude Code trusts root, for a first-run dry run.
func trustLine(check func(string) (bool, error), root string) string {
	if check == nil {
		return "not checked"
	}
	ok, err := check(root)
	switch {
	case err != nil:
		return fmt.Sprintf("not read (%v): the run would stop", err)
	case !ok:
		return fmt.Sprintf("not trusted by Claude Code: run claude in %s once and accept the dialog, or the run stops", root)
	}
	return "trusted"
}

func launcherNote(l launch.Launcher) string {
	switch v := l.(type) {
	case nil:
		return "none found"
	case launch.Agterm:
		return "agterm"
	case launch.Tmux:
		if v.Inside {
			return "tmux (this session)"
		}
		return "tmux (detached)"
	}
	return fmt.Sprintf("%T", l)
}

// upRestore is a later run (spec 6): gather, decide, show the plan, ask,
// carry it out.
func upRestore(p *up.Project, recs []route.Record, o upOptions, d up.Deps, pickErr error, stdout, stderr io.Writer) error {
	if o.argsGiven && !o.dryRun {
		p.ReplaceClaudeArgs(o.claudeArgs)
	}

	steps, now, notes, procs, inc, err := upPlan(p, recs, o.full, "started")
	if err != nil {
		return err
	}
	coordStarts, why := false, "the plan has no coordinator"
	args := p.ClaudeArgs
	if o.argsGiven {
		args = o.claudeArgs
	}
	var model up.ModelChoice
	for _, s := range steps {
		if s.Role == up.RoleCoordinator {
			model = up.StepModel(p, s, args, d)
		}
		switch {
		case s.Role != up.RoleCoordinator:
		case s.Action == up.Resume || s.Action == up.Fresh:
			coordStarts = true
		case s.Action == up.Skip:
			why = "it is skipped: " + s.Why
		default:
			why = "it runs already and is left as it is"
		}
	}
	if !coordStarts && o.hereGiven {
		return fmt.Errorf("%w: --here starts the coordinator in this tab, but no coordinator starts: %s", errUsage, why)
	}
	if !coordStarts {
		// The config's "here" is not applied: no coordinator starts.
		o.here, d.Here = false, nil
	}
	session := ""
	if _, ok := d.Launcher.(launch.Tmux); ok {
		session = ", workspace " + p.Workspace
	}
	printLine(stdout, "project %s (%s)%s, launcher %s", p.ID, p.Root, session, launcherNote(d.Launcher))
	_, _ = fmt.Fprint(stdout, up.Render(steps, now, o.all))
	printNotes(stdout, notes)
	if n := upUnheldNote(p, recs, procs); n != "" {
		printLine(stdout, "note: %s", n)
	}
	if pickErr == nil {
		// The stale shells closed are shown, so the answer covers them.
		d.Stale = up.PlanStale(context.Background(), p, steps, d)
		_, _ = fmt.Fprint(stdout, up.RenderStale(d.Stale))
	}
	if coordStarts {
		printLine(stdout, "%s", restoreWhere(o, steps, d.Stale, pickErr != nil))
		if !coordinatorHeld(steps, d.Stale) {
			printModel(stdout, model, o.dryRun)
		}
		if o.hereNote != "" {
			printLine(stdout, "note: %s", o.hereNote)
		}
	}
	if inc != nil && up.Starts(steps) > 0 {
		// A session the plan starts may be one whose data was not read.
		return fmt.Errorf("%w; nothing started (a session the plan starts may be running already)", inc)
	}
	if o.dryRun {
		_, err := fmt.Fprintln(stdout, "dry run: nothing started")
		return err
	}
	starts := up.Starts(steps)
	if starts > 0 && !o.argsGiven {
		// Saved before qm refused a lone --: a coordinator would not start
		// as qm means, and the workers' cap would read past it.
		if err := up.CheckClaudeArgs(p.ClaudeArgs); err != nil {
			return fmt.Errorf("the saved coordinator arguments: %w (replace them with qm up -- ARGS)", err)
		}
	}
	launched := starts
	if o.here {
		launched-- // the coordinator starts in this tab
	}
	if pickErr != nil && launched > 0 {
		_, _ = fmt.Fprintln(stdout, "no launcher (agterm or tmux) found: qm up will write the launch scripts and record the new sessions' ids, for you to run")
	}
	if starts > 0 && !o.yes {
		if !upTerminal() {
			_, _ = fmt.Fprintln(stderr, "qm up: no terminal to ask in: run qm up --yes to start these sessions")
			return errQuiet
		}
		if !o.cfg.UpConfirm() && upForeground() {
			_, _ = fmt.Fprintln(stdout, notAsked)
		} else {
			_, _ = fmt.Fprint(stdout, "Proceed? [y/N] ")
			line, _ := bufio.NewReader(upStdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				_, err := fmt.Fprintln(stdout, "nothing started")
				return err
			}
		}
	}
	if p.ClearDown() || o.argsGiven {
		if err := up.Save(*p); err != nil {
			return err
		}
	}
	if o.argsGiven {
		_, _ = fmt.Fprintf(stdout, "coordinator claude arguments replaced: %q\n", p.ClaudeArgs)
	}
	if pickErr != nil {
		if starts == 0 {
			return nil
		}
		d.Launcher = nil
	}
	d.Progress = func(line string) { printLine(stdout, "%s", line) }
	before := maps.Clone(p.Sessions)
	outs := up.Apply(context.Background(), p, steps, d)
	// Once everything is started and told, so a tint delays neither.
	defer func() { printNotes(stdout, tintStarted(o.cfg, d.Launcher, outs, before, p.Sessions)) }()
	// A coordinator to start in this tab runs once qm returns (o.pending),
	// whatever happened to the workers; one whose step failed does not.
	for _, out := range outs {
		if out.Here && out.Err == nil {
			o.setPending(p.Root, out)
		}
	}
	if d.Launcher == nil {
		printed := false
		for _, out := range outs {
			if out.Script != "" && !out.Here {
				if !printed {
					_, _ = fmt.Fprintln(stdout, "no launcher (agterm or tmux) found: run each line in a terminal of your choice, then qm up again:")
					printed = true
				}
				_, _ = fmt.Fprintln(stdout, launch.Command(out.Script))
				// What the script starts without (a dropped MCP server), said
				// before anyone runs it.
				warn(stderr, out)
			}
		}
		for _, out := range outs {
			if out.Err == nil && (out.Here || out.Step.Action == up.Leave && out.Ref.Warning != "") {
				warn(stderr, out)
				printResult(stdout, out)
			}
			if out.Err != nil {
				printFailed(stderr, out)
			}
		}
		return errQuiet
	}
	failed := false
	for _, out := range outs {
		warn(stderr, out)
		if out.Err != nil {
			failed = true
			printFailed(stderr, out)
			continue
		}
		printResult(stdout, out)
	}
	attachHint(stdout, d.Launcher, p.Workspace, starts)
	if failed {
		return errQuiet
	}
	return nil
}

// upPlan gathers the project's coordinator and workers the way qm up reads
// them (ps, Claude Code's session files and transcripts, git, gh) and
// decides each one; now is when it decided; notes say what it could read
// only in part (spec 8); the IncompleteError is set when the running
// sessions were not all known, so the plan starts nothing. Without ps there is no duplicate guard, so a ps
// failure is an error ("nothing <nothing>" says what was not done).
func upPlan(p *up.Project, recs []route.Record, full bool, nothing string) ([]up.Step, time.Time, []string, []claudecode.Proc, *claudecode.IncompleteError, error) {
	procs, err := upProcs()
	if err != nil {
		return nil, time.Time{}, nil, nil, nil, fmt.Errorf("%w; nothing %s (without ps qm cannot see which sessions run)", err, nothing)
	}
	claudeDir, err := paths.ClaudeDir()
	if err != nil {
		return nil, time.Time{}, nil, nil, nil, err
	}
	var notes []string
	live, err := claudecode.LiveComplete(context.Background(), claudeDir, procs)
	var inc *claudecode.IncompleteError
	if errors.As(err, &inc) {
		// The plan shows what was read; qm up starts nothing from it
		// (upRestore).
		notes = append(notes, inc.Error())
	} else if err != nil {
		return nil, time.Time{}, nil, nil, nil, err
	} else if n := claudecode.SessionsNote(claudeDir); n != "" {
		notes = append(notes, n)
	}
	cc, err := outcomes.DefaultClaude()
	if err != nil {
		return nil, time.Time{}, nil, nil, nil, err
	}
	handoff, err := up.HandoffDir()
	if err != nil {
		return nil, time.Time{}, nil, nil, nil, err
	}
	check, n := trustOnce()
	if n != "" {
		notes = append(notes, n)
	}
	if n := upGhNote(); n != "" {
		notes = append(notes, n)
	}
	now := time.Now().UTC()
	cands, err := up.Gather(p, recs, up.Env{
		Now: now, Live: live, TranscriptPath: cc.TranscriptIndex(), Trusted: check,
		Finished: up.Finished(*p, upRun), HandoffDir: handoff, Run: upRun,
	})
	if err != nil {
		return nil, time.Time{}, nil, nil, nil, err
	}
	return up.Plan(cands, full, now), now, notes, procs, inc, nil
}

// printNotes prints the plan's notes, one per line.
func printNotes(stdout io.Writer, notes []string) {
	for _, n := range notes {
		printLine(stdout, "note: %s", n)
	}
}

// attachHint prints how to reach sessions started in tmux: attach to the
// detached tmux session, or, inside tmux, switch to the project's one.
func attachHint(stdout io.Writer, l launch.Launcher, workspace string, started int) {
	t, ok := l.(launch.Tmux)
	if !ok || started == 0 {
		return
	}
	if t.Inside {
		printLine(stdout, "switch: tmux switch-client -t %s", launch.Quote("="+workspace))
		return
	}
	printLine(stdout, "attach: tmux attach -t %s", launch.Quote("="+workspace))
}

// warn prints a session's warning (a failed pin, a stale shell left open).
func warn(stderr io.Writer, out up.Outcome) {
	if out.Ref.Warning != "" {
		printLine(stderr, "qm up: warning: %s: %s", out.Step.Name, out.Ref.Warning)
	}
}

// printFailed prints that a session's step failed.
func printFailed(stderr io.Writer, out up.Outcome) {
	printErr(stderr, "qm up: "+plain.Line(out.Step.Name), out.Err)
}

// printResult prints what qm up did with one session.
func printResult(stdout io.Writer, out up.Outcome) { printLine(stdout, "%s", resultLine(out)) }

// resultLine says what qm up did with one session.
func resultLine(out up.Outcome) string {
	s := out.Step
	if out.Here {
		how := "resuming"
		if s.Action == up.Fresh {
			how = "starting fresh as " + out.NewSessionID + ":"
		}
		return fmt.Sprintf("%s %s in this tab (%s)%s", how, s.Name, hereRef(out.Ref), modelSuffix(out.Model))
	}
	switch s.Action {
	case up.Leave:
		return fmt.Sprintf("left %s running", s.Name)
	case up.Skip:
		return fmt.Sprintf("skipped %s: %s", s.Name, s.Why)
	case up.Fresh:
		return fmt.Sprintf("started %s fresh as %s (%s %s)%s", s.Name, out.NewSessionID, out.Ref.Launcher, out.Ref.ID, modelSuffix(out.Model))
	}
	return fmt.Sprintf("resumed %s (%s %s)%s", s.Name, out.Ref.Launcher, out.Ref.ID, modelSuffix(out.Model))
}

// doneCandidates are p's sessions as qm up's Gather shows them, read with
// only what picks the session (the running processes, when ps answers, and
// the transcripts): a worker whose fresh restart never ran shows as the
// session restored in its place. allLive tells whether all running sessions
// are known. p itself is not changed.
func doneCandidates(p up.Project, recs []route.Record) (cands []up.Candidate, allLive bool, err error) {
	live, lerr := upLive()
	cc, err := outcomes.DefaultClaude()
	if err != nil {
		return nil, false, err
	}
	p.Sessions = maps.Clone(p.Sessions)
	cands, err = up.Gather(&p, recs, up.Env{Live: live, TranscriptPath: cc.TranscriptIndex()})
	return cands, lerr == nil, err
}

// upDoneRows reads the states of project id's workers by session id, as qm
// watch does (readWorkersOf), with the sessions in marked read as not done:
// the ones qm up done has just marked. Tests replace it.
var upDoneRows = func(id string, marked []string) (map[string]watch.Row, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	silent, err := cfg.SilentThreshold()
	if err != nil {
		return nil, err
	}
	p, ok, err := up.LoadID(id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNoProject
	}
	p.Done = maps.Clone(p.Done)
	for _, s := range marked {
		delete(p.Done, s)
	}
	// No long-wait bound: the rows are read for what closing a tab needs, and
	// a waiting worker and a long-waiting one are left open alike. A wrong
	// watch.waiting_minutes must not keep a stopped tab open.
	snap, err := readWorkersOf(p, silent, 0)
	if err != nil {
		return nil, err
	}
	rows := map[string]watch.Row{}
	for _, r := range snap.Rows {
		rows[r.SessionID] = r
	}
	return rows, nil
}

// upDone runs qm up done NAME: the worker is finished and never restored.
// The project is QM_PROJECT_ID's when set (a coordinator whose shell sits
// in a worker's worktree), else the current folder's.
func upDone(args []string, stdout, stderr io.Writer) error {
	keepOpen := false
	if i := slices.Index(args, "--keep-open"); i >= 0 {
		keepOpen = true
		args = slices.Delete(slices.Clone(args), i, i+1)
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("%w: qm up done takes one worker name, and --keep-open", errUsage)
	}
	id, where := os.Getenv("QM_PROJECT_ID"), "QM_PROJECT_ID"
	if id == "" {
		// From a linked worktree of the project the main worktree's state
		// answers (up.ProjectFor).
		wd, err := upWorkDir()
		if err != nil {
			return err
		}
		found, ok, err := up.ProjectFor(wd)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: no qm up project here (%s)", up.ErrInput, wd)
		}
		id = found.ID
	}
	sid, never, marked, tabs, err := markDone(id, where, args[0], "", false, stdout, stderr)
	if err != nil {
		return err
	}
	// Once it is saved, so a watch that still saw it recorded leaves no tint,
	// and without the project's lock, which nobody waits for.
	printNotes(stdout, clearTabs(slices.Collect(maps.Values(tabs))...))
	keepDock()
	// After the tab is closed, or left open: a worker marked done is off the
	// project's list either way.
	defer func() { printNotes(stdout, listNote(id)) }()
	also := ""
	if never > 0 {
		also = fmt.Sprintf(", nor %d other session(s) of the name that never ran", never)
	}
	if _, err = fmt.Fprintf(stdout, "marked %s done (%s): qm up will not restore it%s\n", plain.Line(args[0]), sid, also); err != nil {
		return err
	}
	// The scratchpads of the sessions just marked go once the tab is closed
	// or found gone; a tab left open, for any reason, keeps them.
	closed, keep := false, tabLeft
	defer func() { emptyScratch(stdout, args[0], marked, keep, closed, false) }()
	if keepOpen {
		keep = "--keep-open keeps it"
		return nil
	}
	if len(tabs) == 0 {
		printLine(stdout, "worker %s: no terminal session recorded", args[0])
		keep = noTab
		return nil
	}
	// The mark is what qm up done promises: a tab that is not closed, for any
	// reason, is said and is no error, and never undoes it.
	// The states are read as of before the mark: a worker marked done is no
	// longer one of the unfinished workers they are read for.
	rows, rowsErr := upDoneRows(id, slices.Collect(maps.Keys(tabs)))
	if rowsErr != nil {
		printLine(stdout, "worker %s: its terminal session is left open: its state was not read: %v", args[0], rowsErr)
		return nil
	}
	// A tab is closed on positive evidence only. A stopped worker (its turn
	// ended with nothing pending) is closed with the proof qm finish uses. A
	// worker that is gone, or that the unfinished workers no longer list, is
	// closed only in an idle shell. Every other state is left open: working;
	// waiting (its turn ended, but a background task or a wakeup of its own
	// will start it again); silent (it may be either); unknown. qm finish
	// closes those too, since a merged pull request proves the work is done:
	// nothing proves it here, so closing is the coordinator's call.
	idleOnly := map[string]bool{}
	for s := range tabs {
		row, ok := rows[s]
		switch {
		case !ok, row.State == watch.Gone:
			idleOnly[s] = true
		case row.State == watch.Stopped:
		case row.State == watch.Unknown:
			printLine(stdout, "worker %s: its terminal session is left open: its state is not known (the process list was not read)", args[0])
			return nil
		default:
			printLine(stdout, "worker %s: its terminal session is left open: the worker is %s", args[0], row.State)
			return nil
		}
	}
	// No folder: a tab whose claude names no session is not taken for the
	// worker's by its folder, as qm finish does with a merged pull request.
	c := up.Candidate{}
	var gone bool
	if closed, gone, _ = closeWorkerTabs(stdout, stderr, id, args[0], c, tabs, idleOnly); gone {
		keep = ""
	}
	return nil
}

// markDone marks worker name of project id done under the project's lock. It
// returns its session, how many sessions of the name that never ran it marked
// besides (doneOf, when the running sessions are known), every session it
// marked, and the terminal sessions recorded for those, by session id. With
// want set, it marks nothing unless the session it would mark is want
// (otherSession); with mustBeDone, nothing unless each it would mark is marked
// already (errNotDone).
func markDone(id, where, name, want string, mustBeDone bool, stdout, stderr io.Writer) (sid string, never int, marked []string, tabs map[string]launch.SessionRef, err error) {
	unlock, err := up.Lock(id)
	if err != nil {
		return "", 0, nil, nil, err
	}
	defer unlock()
	p, found, err := up.LoadID(id)
	if err != nil {
		return "", 0, nil, nil, err
	}
	if !found {
		return "", 0, nil, nil, fmt.Errorf("%w: no qm up project here (%s)", up.ErrInput, where)
	}
	starting, err := spawn.ListStarting()
	if err != nil {
		return "", 0, nil, nil, err
	}
	recs, err := readUpRecords(stdout)
	if err != nil {
		return "", 0, nil, nil, err
	}
	cands, allLive, err := doneCandidates(p, recs)
	if err != nil {
		return "", 0, nil, nil, err
	}
	if name, err = resolveWorkerName(stderr, "qm up", p, cands, name); err != nil {
		return "", 0, nil, nil, err
	}
	cands, failed, err := doneOf(name, cands, starting)
	if err != nil {
		return "", 0, nil, nil, err
	}
	was := maps.Clone(p.Done)
	sid, never, marked, err = markIn(&p, cands, failed, allLive, name)
	if err != nil {
		return "", 0, nil, nil, err
	}
	if err := markedBefore(was, marked); mustBeDone && err != nil {
		return "", 0, nil, nil, err
	}
	if want != "" && sid != want {
		return "", 0, nil, nil, otherSession(fmt.Sprintf("the newest worker %s is session %s now, not %s: nothing marked", name, sid, want))
	}
	if err := up.Save(p); err != nil {
		return "", 0, nil, nil, err
	}
	tabs = map[string]launch.SessionRef{}
	for s, ref := range up.RecordedTabs(p, recs) {
		if slices.Contains(marked, s) {
			tabs[s] = ref
		}
	}
	return sid, never, marked, tabs, nil
}

// errNotDone is why qm clean leaves a worker that qm finish would mark.
var errNotDone = errors.New("not marked done")

// markedBefore is errNotDone when one of sessions is not in was, what a
// project had marked done before.
func markedBefore(was map[string]time.Time, sessions []string) error {
	for _, sid := range sessions {
		if _, ok := was[sid]; !ok {
			return fmt.Errorf("session %s is %w", sid, errNotDone)
		}
	}
	return nil
}

// markIn marks worker name done in p (up.MarkDone) and, when every running
// session was read (allLive), the attempts of the name that never ran
// (attempts, doneOf's). sid is the worker's session, never how many more it
// marked for the attempts, marked every session it marked. The caller saves p.
func markIn(p *up.Project, cands, attempts []up.Candidate, allLive bool, name string) (sid string, never int, marked []string, err error) {
	now := time.Now().UTC()
	if sid, err = up.MarkDone(p, cands, name, now); err != nil {
		return "", 0, nil, err
	}
	for _, c := range attempts {
		if !allLive {
			break // one may run
		}
		for _, s := range []string{c.SessionID, c.Instead} {
			if s != "" && !p.Done[s].Equal(now) {
				p.Done[s] = now
				never++
			}
		}
	}
	for s, at := range p.Done {
		if at.Equal(now) {
			marked = append(marked, s)
		}
	}
	slices.Sort(marked)
	return sid, never, marked, nil
}

// upCandidates detects the live sessions a first run in root may adopt
// (adopt design 4.1), and returns the Claude folder it read them from.
// Without ps it cannot tell, so a ps failure stops the run.
func upCandidates(root string, all []up.Project, recs []route.Record) (up.Detected, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), upDetectTimeout)
	defer cancel()
	det, claudeDir, err := upDetect(ctx, root, all, recs, nil, nil, false, "nothing started (without ps qm cannot see the running sessions it could adopt; qm up --new starts a new coordinator)")
	if errors.Is(err, errDetectIncomplete) {
		return det, claudeDir, fmt.Errorf("%w: nothing started (a running coordinator may be among the sessions not read); run qm up again, or qm up --new starts a new coordinator", err)
	}
	var inc *claudecode.IncompleteError
	if errors.As(err, &inc) {
		return det, claudeDir, fmt.Errorf("%w; qm up --new starts a new coordinator", err)
	}
	if err != nil {
		return det, claudeDir, err
	}
	upLabelTabs(ctx, det.Candidates)
	return det, claudeDir, nil
}

// upDetect reads the machine and detects the candidates of the project at
// root, all under ctx's deadline; held are the sessions the project holds
// already (nil on a first run). procs is the process list to use (nil: read
// it); quick reads only what makes a session a candidate. psFail says what
// was not done when ps fails, for the error.
func upDetect(ctx context.Context, root string, all []up.Project, recs []route.Record, held map[string]bool, procs []claudecode.Proc, quick bool, psFail string) (up.Detected, string, error) {
	claudeDir, err := paths.ClaudeDir()
	if err != nil {
		return up.Detected{}, "", err
	}
	if procs == nil {
		// A ps that stalls stops at the deadline: the project lock is never
		// held past it.
		if procs, err = upProcsCtx(ctx); err != nil {
			if ctx.Err() != nil {
				return up.Detected{}, claudeDir, errDetectIncomplete
			}
			return up.Detected{}, "", fmt.Errorf("%w; %s", err, psFail)
		}
	}
	read := claudecode.LiveComplete
	if quick {
		read = claudecode.LiveCtx // a hint only
	}
	live, err := read(ctx, claudeDir, procs)
	if err != nil && ctx.Err() != nil {
		return up.Detected{}, claudeDir, errDetectIncomplete
	}
	var inc *claudecode.IncompleteError
	if errors.As(err, &inc) {
		return up.Detected{}, claudeDir, fmt.Errorf("%w; nothing adopted or started (a session of this project may be among those not read)", err)
	}
	if err != nil {
		return up.Detected{}, "", err
	}
	cc, err := outcomes.DefaultClaude()
	if err != nil {
		return up.Detected{}, "", err
	}
	det := up.Detect(root, all, recs, up.DetectEnv{
		Procs: procs, Live: live, Worktrees: up.Worktrees(ctx, root, upRun),
		TranscriptPath: cc.TranscriptIndex(), Run: upRun, SelfPID: upSelfPID(procs), Held: held,
		Ctx: ctx, Quick: quick,
	})
	if ctx.Err() != nil {
		// A probe cut short leaves the list empty or partial: never act on it.
		return up.Detected{}, claudeDir, errDetectIncomplete
	}
	return det, claudeDir, nil
}

// upDetectTimeout bounds a first run's and a later adoption's detection,
// and the tab labels that follow it.
var upDetectTimeout = 10 * time.Second

// errDetectIncomplete: the detection's deadline passed before it read every
// running session, so its candidate list may be empty or partial.
var errDetectIncomplete = errors.New("the running sessions in the project's folders were not all read before the deadline")

// upLabelTabs names the tabs of the candidates, for the printed list only;
// without agterm there are none. It runs under the detection's deadline.
func upLabelTabs(ctx context.Context, cands []up.AdoptCandidate) {
	if len(cands) == 0 {
		return
	}
	// Every window's tabs; a partial read labels the ones it read.
	if wss, err := upAgtermCtl.AllWorkspaces(ctx); err == nil || errors.Is(err, launch.ErrPartial) {
		up.LabelTabs(ctx, cands, wss, upTermOf)
	}
}

// upAdoptLater is qm up --adopt on a project with state (adopt design 4.8):
// it adopts workers only and restores nothing. The project lock, held by the
// caller unless this is a dry run, covers the questions.
func upAdoptLater(p *up.Project, recs []route.Record, o upOptions, d up.Deps, stdout, stderr io.Writer) error {
	all, err := up.All()
	if err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(context.Background(), upDetectTimeout)
	defer cancel()
	det, claudeDir, err := upDetect(dctx, p.Root, all, recs, up.Held(*p, recs), nil, false, "nothing adopted (without ps qm cannot see the running sessions it could adopt)")
	if errors.Is(err, errDetectIncomplete) {
		return fmt.Errorf("%w: nothing adopted; run qm up --adopt again", err)
	}
	if err != nil {
		return err
	}
	if note := claudecode.SessionsNote(claudeDir); note != "" {
		return fmt.Errorf("%s; qm up cannot see which sessions run in this project, so it adopts nothing", note)
	}
	cands := det.Candidates
	if len(cands) == 0 {
		return errors.New("no running session to adopt")
	}
	interactive := !o.yes && upTerminal()
	var ids []string
	if !interactive {
		ids = up.RecordedWorkers(cands)
	}
	if interactive || len(ids) == 0 {
		upLabelTabs(dctx, cands)
	}
	rows := up.RenderCandidates(cands, time.Now().UTC())
	const hint = "run qm up --adopt in a terminal to pick it"
	if !interactive && len(ids) == 0 {
		_, _ = fmt.Fprintf(stderr, "qm up: running Claude sessions in the project's folders that the project does not hold:\n%s", rows)
		if slices.ContainsFunc(cands, func(c up.AdoptCandidate) bool { return !c.Subfolder }) {
			_, _ = fmt.Fprintf(stderr, "%s\n", hint)
		}
		return errors.New("no running session to adopt")
	}
	if interactive && o.dryRun {
		_, err := fmt.Fprintf(stdout, "running Claude sessions in the project's folders that the project does not hold:\n%sqm up --adopt would ask which of these to adopt as workers\n(dry run: nothing adopted)\n", rows)
		return err
	}
	var in *bufio.Reader
	if interactive {
		_, _ = fmt.Fprintf(stdout, "running Claude sessions in the project's folders that the project does not hold:\n%s", rows)
		in = bufio.NewReader(upStdin)
		if ids, err = up.AskWorkers(cands, in, stdout); err != nil {
			return err
		}
		if len(ids) == 0 {
			_, err := fmt.Fprintln(stdout, "nothing adopted")
			return err
		}
	}
	ad := upAdoptDeps(d, claudeDir)
	ap, err := up.PlanAdoptWorkers(context.Background(), *p, all, cands, ids, ad)
	if err != nil {
		return err
	}
	if o.dryRun && !interactive {
		// A dry run shows the rows as well as the plan (design 4.8).
		upLabelTabs(dctx, cands)
		_, _ = fmt.Fprintf(stdout, "running Claude sessions in the project's folders that the project does not hold:\n%s", up.RenderCandidates(cands, time.Now().UTC()))
	}
	_, _ = fmt.Fprint(stdout, up.RenderAdopt(ap))
	if !interactive && slices.ContainsFunc(ap.Left, func(c up.AdoptCandidate) bool { return !c.Subfolder }) {
		_, _ = fmt.Fprintln(stdout, hint)
	}
	if o.dryRun {
		_, err := fmt.Fprintln(stdout, "(dry run: nothing adopted)")
		return err
	}
	if in != nil {
		_, _ = fmt.Fprint(stdout, "Proceed? [y/N] ")
		line, _ := in.ReadString('\n')
		// Piped input is not echoed: end the prompt's line, so the last line
		// of the run stands alone.
		_, _ = fmt.Fprintln(stdout)
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			_, err := fmt.Fprintln(stdout, "nothing adopted")
			return err
		}
	}
	planned := len(ap.Notes)
	if err := up.Adopt(context.Background(), &ap, ad); err != nil {
		return err
	}
	printNotes(stdout, append(ap.Notes[planned:], tintAdopted(o.cfg, &ap)...))
	_, err = fmt.Fprintf(stdout, "project %s: adopted %d worker(s); nothing restarted\n", p.ID, len(ap.Workers))
	return err
}

// upNoteTimeout bounds the restore's note: its detection and every
// subprocess of it share this one deadline (adopt design 4.8).
var upNoteTimeout = 10 * time.Second

// upNoteRunning counts the note's detections still running: one that
// outlasts the deadline goes on (its subprocesses cancelled) after the
// restore stops waiting for it, until the process exits. Tests wait on it
// before they put back what it reads.
var upNoteRunning sync.WaitGroup

// upUnheldNote is the note a restore prints when running sessions in the
// project's folders are not in the project (adopt design 4.8), "" when there
// are none. It is a hint: any failure, and a detection that outlasts the
// deadline (which cancels its subprocesses), give "". procs is the process
// list the restore read already.
func upUnheldNote(p *up.Project, recs []route.Record, procs []claudecode.Proc) string {
	ctx, cancel := context.WithTimeout(context.Background(), upNoteTimeout)
	defer cancel()
	root, held := p.Root, up.Held(*p, recs)
	res := make(chan int, 1)
	upNoteRunning.Add(1)
	go func() {
		defer upNoteRunning.Done()
		// The reads stop between files and sessions once ctx ends; a single
		// read that stalls (a hung mount) keeps this goroutine until it
		// returns or qm exits: the restore does not wait for it.
		all, err := up.AllCtx(ctx)
		if err != nil {
			res <- 0
			return
		}
		det, claudeDir, err := upDetect(ctx, root, all, recs, held, procs, true, "")
		if err != nil || ctx.Err() != nil || claudecode.SessionsNote(claudeDir) != "" {
			res <- 0
			return
		}
		n := 0
		for _, c := range det.Candidates {
			if !c.Subfolder {
				n++
			}
		}
		res <- n
	}()
	select {
	case n := <-res:
		if n > 0 {
			return fmt.Sprintf("%d running session(s) in the project's folders are not in the project: qm up --adopt lists them", n)
		}
	case <-ctx.Done():
	}
	return ""
}

// upAdoptDeps wires the machine into up.AdoptDeps: agterm and tmux through
// their own control commands, whatever launcher was picked.
func upAdoptDeps(d up.Deps, claudeDir string) up.AdoptDeps {
	a, t := upAgtermCtl, upTmuxCtl
	return up.AdoptDeps{
		Workspaces: a.AllWorkspaces, Pin: a.Pin, PaneOf: t.PaneOf,
		TermOf:      func(pid int) (claudecode.TermEnv, error) { return upTermOf(context.Background(), pid) },
		WindowPanes: t.WindowPanes,
		PaneRuns: func(ctx context.Context, windowID string, pid int) (bool, error) {
			return upPaneRuns(ctx, windowID, pid)
		},
		Live: func() (map[string]claudecode.LiveSession, error) {
			procs, err := upProcs()
			if err != nil {
				return nil, err
			}
			return claudecode.LiveComplete(context.Background(), claudeDir, procs)
		},
		Procs: upProcs, Foreground: upForegroundOf,
		Trusted: d.Trusted, Log: d.Log, Now: d.Now, Config: d.Coordinator,
		// Read again during adoption: its notes were printed by the run's
		// first read.
		Records: func() ([]route.Record, error) { return readUpRecords(io.Discard) },
		// Signal 0 checks that the process exists; EPERM: it runs as
		// another user.
		Running: func(pid int) bool {
			err := syscall.Kill(pid, 0)
			return err == nil || errors.Is(err, syscall.EPERM)
		},
	}
}

// upAdopt is a first run with live sessions in the project's folders (adopt
// design 4.1): --adopt picks without asking; --yes or no terminal refuses;
// a terminal asks. The project lock, held by the caller, covers the
// questions.
func upAdopt(root string, all []up.Project, det up.Detected, claudeDir string, o upOptions, d up.Deps, stdout, stderr io.Writer) error {
	cands := det.Candidates
	if main, ok := upLinkedWorktree(root); ok && o.adoptCoordinator == "" {
		// A coordinator whose shell sits in a worker's worktree would make
		// that worker the coordinator of a project of its own.
		return fmt.Errorf("%s is a linked worktree of %s: run qm up in %s; to adopt here all the same, name the coordinator with qm up --adopt-coordinator ID (qm up --new starts a new coordinator here)", root, main, main)
	}
	rows := up.RenderCandidates(cands, time.Now().UTC())
	if o.dryRun && !o.adopt {
		would := "qm up would ask which to adopt as the coordinator and the workers (qm up --adopt picks without asking; qm up --new starts a new coordinator beside them)"
		if o.yes || !upTerminal() {
			would = "qm up would refuse: adopt them with qm up --adopt, or start a new coordinator beside them with qm up --new"
		}
		_, err := fmt.Fprintf(stdout, "first run in %s: live Claude sessions in the project's folders:\n%s%s\n(dry run: nothing adopted)\n", plain.Line(root), rows, would)
		return err
	}
	var ch up.Choice
	var in *bufio.Reader
	var err error
	switch {
	case o.adopt:
		if ch, err = up.ChooseAuto(det, root, o.adoptCoordinator); err != nil {
			return err
		}
	case o.yes || !upTerminal():
		_, _ = fmt.Fprintf(stderr, "qm up: live Claude sessions in the project's folders:\n%sadopt them with qm up --adopt, or start a new coordinator beside them with qm up --new\n", rows)
		return errQuiet
	default:
		_, _ = fmt.Fprintf(stdout, "live Claude sessions in the project's folders:\n%s", rows)
		in = bufio.NewReader(upStdin)
		if ch, err = up.AskAdopt(cands, in, stdout); err != nil {
			return err
		}
		if ch.New {
			return upStartFirst(root, o, d, stdout, stderr)
		}
		if o.hereGiven {
			return fmt.Errorf("%w: --here starts a coordinator in this tab, but adopting a running one starts none", errUsage)
		}
	}
	ad := upAdoptDeps(d, claudeDir)
	ap, err := up.PlanAdopt(context.Background(), root, all, cands, ch, o.claudeArgs, o.argsGiven, ad)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprint(stdout, up.RenderAdopt(ap))
	if o.dryRun {
		_, err := fmt.Fprintln(stdout, "(dry run: nothing adopted)")
		return err
	}
	if in != nil {
		_, _ = fmt.Fprint(stdout, "Proceed? [y/N] ")
		line, _ := in.ReadString('\n')
		// Piped input is not echoed: end the prompt's line, so the last line
		// of the run stands alone.
		_, _ = fmt.Fprintln(stdout)
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			_, err := fmt.Fprintln(stdout, "nothing adopted")
			return err
		}
	}
	planned := len(ap.Notes)
	if err := up.Adopt(context.Background(), &ap, ad); err != nil {
		return err
	}
	printNotes(stdout, append(ap.Notes[planned:], tintAdopted(o.cfg, &ap)...))
	where := " in workspace " + plain.Line(ap.Project.Workspace)
	if ap.Project.Launcher == "agterm" {
		// The saved workspace is a label: no tab was moved into it.
		where = ""
	}
	_, err = fmt.Fprintf(stdout, "project %s: adopted coordinator %s and %d worker(s)%s; nothing restarted\n", ap.Project.ID, plain.Line(ap.Project.Coordinator.Name), len(ap.Workers), where)
	return err
}

// upHandoff runs qm up handoff: it prints the handoff note path of the
// project's coordinator (QM_PROJECT_ID's project, else the current
// folder's) and creates its folder, for a coordinator qm up adopted, which
// has no QM_HANDOFF until its next restart.
func upHandoff(args []string, stdout io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("%w: qm up handoff takes no arguments", errUsage)
	}
	var p up.Project
	if id := os.Getenv("QM_PROJECT_ID"); id != "" {
		found, ok, err := up.LoadID(id)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: no qm up project here (QM_PROJECT_ID %s)", up.ErrInput, id)
		}
		p = found
	} else {
		wd, err := upWorkDir()
		if err != nil {
			return err
		}
		found, ok, err := up.ProjectFor(wd)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: no qm up project here (%s)", up.ErrInput, wd)
		}
		p = found
	}
	// Only the coordinator writes its handoff note: a worker or a side
	// session with the coordinator plugin would overwrite it.
	ids, err := callerSessions()
	if err != nil {
		return fmt.Errorf("the calling session not read: %w", err)
	}
	if p.Coordinator.ID == "" || !slices.Contains(ids, p.Coordinator.ID) {
		return fmt.Errorf("%w: not this project's coordinator: qm up handoff is for the session qm up adopted as %s's coordinator", up.ErrInput, p.ID)
	}
	path, err := up.HandoffPath(p.ID, p.Coordinator.Name)
	if err != nil {
		return err
	}
	return printPath(stdout, path)
}
