package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

const cleanUsage = `usage:
  qm clean [--all] [--yes]   show what of this project's finished workers and
                             old reviews would be removed, or with --yes remove
                             it, and prune the worktree entries whose folder is
                             gone; with --all of every project qm has records of
`

// goneNamed is how many projects whose folder is gone are named.
const goneNamed = 5

// pruneRun runs git worktree prune and returns what git said.
var pruneRun = up.ExecSaid

func init() {
	commands["clean"] = command{"remove what finished workers and old reviews left: qm clean [--all] [--yes]", runClean}
}

// runClean runs qm clean. Exit 1 when a step of qm finish failed after its
// proof, a worker was not marked done after all or is another session now, a
// review folder or worktree entry that was to go stayed, or a prune failed, and
// when qm clean itself could not start; 2 on bad input, or outside a recorded project; else 0.
func runClean(args []string, stdout, stderr io.Writer) int {
	defer stopOnSilentTmux("qm clean", stderr)()
	err := cleanMain(args, stdout, stderr)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage), errors.Is(err, up.ErrInput):
		printErr(stderr, "qm clean", err)
		_, _ = fmt.Fprint(stderr, cleanUsage)
		return 2
	case errors.Is(err, errQuiet):
		return 1
	}
	printErr(stderr, "qm clean", err)
	return 1
}

// cleaner is one run of qm clean: for each worker it takes, qm finish, or
// without yes its dry run (finishOne), the folders of old reviews, and git's
// own prune of the worktree entries whose folder is gone. Nothing else is
// removed.
type cleaner struct {
	yes            bool
	stdout, stderr io.Writer
	recs           []route.Record
	starting       []spawn.Starting
	unread         error // a worker being started that was not read
	freed          up.Usage
	failed         bool
}

func (c *cleaner) say(format string, args ...any) { printLine(c.stdout, format, args...) }

func cleanMain(args []string, stdout, stderr io.Writer) error {
	var all, yes bool
	flags := flag.NewFlagSet("qm clean", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprint(stderr, cleanUsage) }
	flags.BoolVar(&all, "all", false, "every project qm has records of")
	flags.BoolVar(&yes, "yes", false, "remove it")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	projects, err := cleanProjects(all, stderr)
	if err != nil {
		return err
	}
	c := &cleaner{yes: yes, stdout: stdout, stderr: stderr}
	// Listed before the log is read (spawn.AddStarting).
	starting, bad, err := spawn.ReadableStarting()
	if err != nil {
		return err
	}
	for _, err := range bad {
		printErr(stderr, "a worker being started is left out", err)
		c.unread = errors.New("a worker being started was not read, and `qm finish` stops at that")
	}
	c.starting = starting
	if c.recs, err = recordsWith(starting, stderr); err != nil {
		return err
	}
	var there []up.Project
	gone, reviewsToo := 0, ", its review folders too"
	if all {
		reviewsToo = ""
	}
	for _, p := range projects {
		if info, err := os.Stat(p.Root); err == nil && info.IsDir() {
			there = append(there, p)
			c.say("project %s in %s", filepath.Base(p.Root), p.Root)
			c.workers(p)
			continue
		}
		if gone++; gone <= goneNamed {
			c.say("project %s is skipped%s: its folder is moved, deleted, or on a disk that is not there", p.Root, reviewsToo)
		}
	}
	if gone > goneNamed {
		c.say("and %d more project(s) whose folder is gone", gone-goneNamed)
	}
	if all || len(there) > 0 {
		c.reviews(there, all)
	}
	flag := ""
	if all {
		flag = "--all "
	}
	if yes {
		c.say("removed in all: %s of worktrees and review folders", c.freed)
	} else {
		c.say("in all: %s of worktrees and review folders; nothing was removed, `qm clean %s--yes` removes it", c.freed, flag)
		c.say("scratchpads are listed by `qm disk`")
	}
	if c.failed {
		return errQuiet
	}
	return nil
}

// cleanProjects are the project qm finish acts in, or with all every project
// qm has a state of.
func cleanProjects(all bool, stderr io.Writer) ([]up.Project, error) {
	if !all {
		p, _, err := finishProject()
		if errors.Is(err, up.ErrInput) {
			err = fmt.Errorf("%w; --all takes every project", err)
		}
		return []up.Project{p}, err
	}
	projects, bad, err := up.AllReadable(context.Background())
	for _, err := range bad {
		printErr(stderr, "a project is left out", err)
	}
	return projects, err
}

// workers finishes the workers of p that are marked done, do not run and have
// an extra worktree there still, and lists the other worktrees.
func (c *cleaner) workers(p up.Project) {
	d := up.Disk{Projects: []up.Project{p}, FinishRoot: p.Root, Records: c.recs, Run: diskRun, Procs: finishProcs, Now: time.Now()}
	there, repos := d.ExtraWorktrees(context.Background())
	picks := finishPicks(p, c.recs, c.starting, c.stderr)
	owned := map[string]bool{}
	for _, r := range c.recs {
		for _, dir := range []string{r.Cwd, r.Worktree} {
			if real, err := filepath.EvalSymlinks(dir); err == nil && r.Kind == "worker" {
				owned[real] = true
			}
		}
	}
	for _, it := range there.Items {
		folder, err := filepath.EvalSymlinks(it.Name)
		if err != nil {
			folder = it.Name
		}
		known := false
		for _, w := range picks {
			if w.folder != folder {
				continue
			}
			known = true
			if why := c.keep(p.ID, w); why != "" {
				c.say("left worktree %s, %s: worker %s: %s", it.Name, it, w.name, why)
			} else if c.finish(p.ID, w) {
				c.freed = c.freed.Plus(it.Usage)
				break
			}
		}
		switch {
		case known:
		case owned[folder]:
			c.say("left worktree %s, %s: a worker is recorded with it, but `qm finish` takes none for it in this project", it.Name, it)
		default:
			c.say("left worktree %s, %s: no worker of qm owns it; %s", it.Name, it, it.Why)
		}
	}
	for _, n := range there.Notes {
		c.say("note: %s", n)
	}
	for _, r := range repos {
		c.prune(r)
	}
}

// prune says what of a repository's worktree entries whose folder is gone would
// be pruned, or with yes prunes them, where up allows it.
func (c *cleaner) prune(r up.GonePrune) {
	if c.yes {
		// Looked at again: finishing the workers took a while.
		now, err := lookPrune(r.Main)
		gone := ""
		switch {
		case err != nil:
			gone = "the worktrees were not listed: " + oneLine(err.Error())
		case now.Main != r.Main:
			gone = "what git finds there is another repository now, " + now.Main
		}
		if gone != "" {
			if len(r.Entries) > 0 {
				c.leftEntries(r.Main, r.Entries.String(), gone)
				c.failed = c.failed || r.Why == ""
			}
			return
		}
		r = now
	}
	switch {
	case len(r.Entries) == 0:
	case r.Why != "":
		c.leftEntries(r.Main, r.Entries.String(), r.Why)
	case !c.yes:
		c.say("would prune %d worktree entry(ies) whose folder is gone, of %s: %s (git worktree prune)", len(r.Entries), r.Main, r.Entries)
	default:
		c.runPrune(r)
	}
}

// runPrune runs git worktree prune for r: what went is what is listed no more.
// git exits 0 when it could not delete all of a folder, so anything it said
// fails the run.
func (c *cleaner) runPrune(r up.GonePrune) {
	ctx, cancel := context.WithTimeout(context.Background(), finishStepTimeout)
	defer cancel()
	said, err := pruneRun(ctx, r.Main, "git", "worktree", "prune")
	after, listErr := lookPrune(r.Main)
	var went, stayed up.GoneEntries
	for _, e := range r.Entries {
		if listErr != nil || after.Lists(e.Path) {
			stayed = append(stayed, e)
		} else {
			went = append(went, e)
		}
	}
	if len(went) > 0 {
		c.say("pruned %d worktree entry(ies) of %s: %s", len(went), r.Main, went)
	}
	if err == nil && said == "" && len(stayed) == 0 {
		return
	}
	c.failed = true
	var why []string
	if len(stayed) > 0 {
		why = append(why, stayed.String())
	}
	switch {
	case listErr != nil:
		why = append(why, "the worktrees were not listed after `git worktree prune`: "+oneLine(listErr.Error()))
	case len(stayed) > 0:
		why = append(why, "still listed after `git worktree prune`")
	}
	if err != nil {
		why = append(why, oneLine(err.Error()))
	} else if said != "" {
		why = append(why, "`git worktree prune` said: "+oneLine(said))
	}
	c.say("left worktree entries whose folder is gone, of %s: %s", r.Main, strings.Join(why, ": "))
}

func (c *cleaner) leftEntries(main, names, why string) {
	c.say("left worktree entries whose folder is gone, of %s: %s: %s", main, names, why)
}

// lookPrune is what a prune in the repository at main would do now.
func lookPrune(main string) (up.GonePrune, error) {
	ctx, cancel := context.WithTimeout(context.Background(), finishStepTimeout)
	defer cancel()
	return up.PruneOf(ctx, diskRun, main)
}

func oneLine(s string) string { return strings.ReplaceAll(strings.TrimSpace(s), "\n", "; ") }

// keep says why worker w of project id is not one to finish; "" when it is.
// It is a filter: the proof is qm finish's own.
func (c *cleaner) keep(id string, w picked) string {
	command := "; `qm finish " + launch.Quote(w.name) + "` cleans up after it once its pull request is merged"
	switch {
	case c.unread != nil:
		return c.unread.Error()
	case w.err != nil:
		return w.err.Error()
	case w.c.SessionID == "":
		return "no session id is recorded for it"
	}
	p, found, err := up.LoadID(id)
	if err != nil || !found {
		return errors.Join(err, errors.New("the project was not read")).Error()
	}
	if _, done := p.Done[w.c.SessionID]; !done {
		return "not marked done" + command
	}
	switch live, err := scratchLive(); {
	case err != nil:
		return "the running sessions were not read: " + err.Error()
	case live[w.c.SessionID]:
		return "still runs" + command
	}
	return ""
}

// finish runs qm finish for worker w of project id, dry without yes, and says
// whether its worktree went, or would. A worker qm finish does not take for
// want of proof was never to go, so that is no failure.
func (c *cleaner) finish(id string, w picked) bool {
	command := "qm finish "
	if !c.yes {
		command += "--dry-run "
	}
	c.say("worker %s: `%s`", w.name, command+launch.Quote(w.name))
	p, found, err := up.LoadID(id)
	if err == nil && !found {
		err = errors.New("the project was not read")
	}
	removed := ""
	if err == nil {
		removed, err = finishOne(c.stdout, c.stderr, p, p.Root, w.name, !c.yes, true, w.c.SessionID)
	}
	switch {
	case errors.Is(err, errQuiet):
		c.failed = true
	case err != nil:
		c.say("worker %s: left: %v", w.name, err)
		c.failed = c.failed || errors.Is(err, errNotDone) || errors.As(err, new(otherSession))
		return false
	}
	return removed != ""
}

// reviews removes the old review folders of projects, or with all each,
// whatever project it names, or none.
func (c *cleaner) reviews(projects []up.Project, all bool) {
	cfg, err := config.Load()
	days := 0
	if err == nil {
		days, err = cfg.ReviewsDays()
	}
	if err != nil {
		c.say("review folders are left: the config does not read: %v", err)
		return
	}
	dir, err := spawn.ReviewsDir()
	if err != nil {
		c.say("review folders are left: %v", err)
		return
	}
	old := up.OldReviews{Dir: dir, Days: days, Now: time.Now(), DryRun: !c.yes, All: all, Say: func(line string) { c.say("%s", line) }}
	for _, p := range projects {
		old.Projects = append(old.Projects, p.ID)
	}
	removed, stayed := old.Remove()
	c.freed = c.freed.Plus(removed)
	c.failed = c.failed || stayed
}
