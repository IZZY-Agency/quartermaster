package main

import (
	"io"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/hooks"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// noTab is why scratchpads stay when qm had no tab to close or find gone.
const noTab = "no terminal session is recorded for it, so none was closed"

// tabLeft is why they stay when a tab of the worker is not closed.
const tabLeft = "its tab was left open"

// emptyScratch empties the scratchpads of sessions, the ones qm has just
// marked done for worker name, and says each as it goes or why it stays
// (up.Scratch). keep, when set, says why all are left; closed says qm just
// closed a tab of the worker; with dry nothing is removed.
func emptyScratch(stdout io.Writer, name string, sessions []string, keep string, closed, dry bool) {
	cfg, err := config.Load()
	if !cfg.ScratchCleanup() {
		return
	}
	if err != nil {
		// It may be the config that turns this off.
		keep = "the config does not read: " + err.Error()
	}
	up.Scratch{
		Recorded: hooks.RecordedScratch, Sessions: hooks.ScratchSessions,
		Live: scratchLive, Sleep: finishSleep,
		Closed: closed, DryRun: dry, Keep: keep,
		Say: func(line string) { printLine(stdout, "worker %s: %s", name, line) },
	}.Empty(sessions)
}

// scratchLive are the sessions running now: those the session files name,
// and those in the arguments of a claude, which keep the old id after /clear.
func scratchLive() (map[string]bool, error) {
	live, err := finishLive()
	if err != nil {
		return nil, err
	}
	procs, err := upProcs()
	if err != nil {
		return nil, err
	}
	for _, p := range procs {
		if args, ok := claudecode.ClaudeArgs(p.Cmd); ok {
			if id, _ := claudecode.SessionOfArgs(args); id != "" {
				live[id] = true
			}
		}
	}
	return live, nil
}
