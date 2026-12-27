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

	"github.com/IZZY-Agency/quartermaster/internal/hooks"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

const diskUsage = `usage:
  qm disk [--all]   what this project's sessions left on disk, or with --all
                    those of every project qm has records of; changes nothing
`

func init() {
	commands["disk"] = command{"show what a project's sessions left on disk: qm disk [--all]", runDisk}
}

// diskRun runs git and gh for qm disk, diskTerminal says whether standard
// error is a terminal, and diskTemps is up.Disk's Temps; tests replace them.
var (
	diskRun      up.DirRunner = up.ExecRead
	diskTerminal              = func() bool { return isTTY(os.Stderr.Fd()) }
	diskTemps    func() []string
)

// runDisk runs qm disk. Exit 0 when the report was made, 2 on bad input or
// outside a recorded project, else 1.
func runDisk(args []string, stdout, stderr io.Writer) int {
	err := diskMain(args, stdout, stderr)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage), errors.Is(err, up.ErrInput):
		printErr(stderr, "qm disk", err)
		_, _ = fmt.Fprint(stderr, diskUsage)
		return 2
	}
	printErr(stderr, "qm disk", err)
	return 1
}

func diskMain(args []string, stdout, stderr io.Writer) error {
	var all bool
	fs := flag.NewFlagSet("qm disk", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, diskUsage) }
	fs.BoolVar(&all, "all", false, "every project qm has records of")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	terminal := diskTerminal()
	if terminal {
		printLine(stderr, "qm disk: looking for the repositories")
	}
	d, of, err := newDisk(all, stderr)
	if err != nil {
		return err
	}
	printLine(stdout, "%s", of)
	if terminal {
		d.Measuring = func(what string) { printLine(stderr, "qm disk: measuring %s", what) }
	}
	var total up.Usage
	d.Report(context.Background(), func(g up.DiskGroup) {
		total = total.Plus(g.Total())
		printGroup(stdout, g, d.Now)
	})
	printLine(stdout, "in all: %s", total)
	return nil
}

// printGroup prints a group of the report: its total, then each item with its
// size, its age (the last write) and what is to be said of it. One with
// nothing in it is not printed.
func printGroup(stdout io.Writer, g up.DiskGroup, now time.Time) {
	if len(g.Items) == 0 && len(g.Notes) == 0 {
		return
	}
	printLine(stdout, "%s: %s", g.Title, g.Total())
	for _, it := range g.Items {
		size, age := "-", "-"
		if !it.Written.IsZero() {
			size, age = strings.TrimPrefix(it.String(), "about "), questions.Age(now.Sub(it.Written))
		}
		printLine(stdout, "%12s %5s  %s: %s", size, age, it.Name, it.Why)
	}
	for _, n := range g.Notes {
		printLine(stdout, "%12s %5s  %s", "", "", n)
	}
}

// newDisk is what the report is made from: the project qm finish acts in, so
// that the commands the report names mean the same worker, or with all every
// project qm has a state of. of is the report's first line: which project it
// is for. What of qm's own state cannot be read is said on stderr, and the
// rest goes on.
func newDisk(all bool, stderr io.Writer) (d up.Disk, of string, err error) {
	d = up.Disk{
		All: all, Run: diskRun, Procs: finishProcs, Live: scratchLive,
		Recorded: hooks.RecordedScratch, Sessions: hooks.ScratchSessions, Temps: diskTemps, Now: time.Now(),
	}
	d.ByVariable = os.Getenv("QM_PROJECT_ID") != "" // set, whether or not it names one
	p, where, err := finishProject()
	switch {
	case err == nil:
		d.FinishRoot = p.Root
		d.Projects = []up.Project{p}
		of = "project " + filepath.Base(p.Root) + " in " + p.Root
		if where == "QM_PROJECT_ID" {
			of += " (QM_PROJECT_ID)"
		}
	case !all && errors.Is(err, up.ErrInput):
		return d, "", fmt.Errorf("%w; --all takes every project", err)
	case !all:
		return d, "", err
	case !errors.Is(err, up.ErrInput):
		printErr(stderr, "the project of this folder was not read", err)
	}
	if all {
		projects, bad, err := up.AllReadable(context.Background())
		if err != nil {
			return d, "", err
		}
		for _, err := range bad {
			printErr(stderr, "a project is left out", err)
		}
		d.Projects = projects
		if of == "" {
			of = "every recorded project; `qm finish` acts in none of them here"
		} else {
			of = "every recorded project; `qm finish` acts in " + of
		}
	}
	// Listed before the log is read (spawn.AddStarting).
	starting, bad, err := spawn.ReadableStarting()
	if err != nil {
		return d, "", err
	}
	for _, err := range bad {
		printErr(stderr, "a worker being started is left out", err)
	}
	if d.Records, err = recordsWith(starting, stderr); err != nil {
		return d, "", err
	}
	if d.FinishRoot != "" && len(bad) == 0 { // qm finish stops at a bad one
		d.Finish = map[string]up.Candidate{}
		for _, w := range finishPicks(p, d.Records, starting, stderr) {
			if w.err == nil && w.folder != "" {
				d.Finish[w.folder] = w.c
			}
		}
	}
	if d.ReviewsDir, err = spawn.ReviewsDir(); err != nil {
		return d, "", err
	}
	d.HandoffDir, err = up.HandoffDir()
	return d, of, err
}

// picked is what qm finish NAME takes for the worker name of a project: c, or
// err why it refuses. folder is the resolved folder it would clean up, or one
// refused is recorded with; "" when it is not there.
type picked struct {
	name   string
	c      up.Candidate
	folder string
	err    error
}

// finishPicks are the workers of project p, each as qm finish takes it by its
// name (finishPick).
func finishPicks(p up.Project, recs []route.Record, starting []spawn.Starting, stderr io.Writer) (out []picked) {
	cands, _, err := doneCandidates(p, recs)
	if err != nil {
		printErr(stderr, "no worker is named: the sessions were not read", err)
		return nil
	}
	seen := map[string]bool{}
	for _, w := range cands {
		if w.Role != up.RoleWorker || seen[w.Name] {
			continue
		}
		seen[w.Name] = true
		name, c, _, _, err := finishPick(io.Discard, p, cands, starting, w.Name)
		if err == nil && name != w.Name {
			err = fmt.Errorf("`qm finish %s` takes worker %s", w.Name, name)
		}
		if err != nil {
			c = w
		}
		dir := c.Cwd
		if c.Record != nil && c.Record.Worktree != "" {
			dir = c.Record.Worktree
		}
		folder, ferr := filepath.EvalSymlinks(dir)
		if ferr != nil {
			folder = ""
		}
		out = append(out, picked{w.Name, c, folder, err})
	}
	return out
}
