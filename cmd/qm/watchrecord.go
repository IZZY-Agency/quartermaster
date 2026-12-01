package main

import (
	"io"

	"github.com/IZZY-Agency/quartermaster/internal/hooks"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

func init() {
	// The coordinator's watch-gate reads the workers the way qm watch does.
	hooks.ProjectWorkers = workersSnapshot
}

// recordWatch records that a watch of project id (of names, none: every
// worker) runs, for the coordinator's watch-gate hook, and returns what frees
// the record. A record that cannot be made is a note, not an error: the watch
// itself works without it.
func recordWatch(stderr io.Writer, id string, names []string) (release func()) {
	state, err := paths.StateDir()
	if err == nil {
		var reg *watch.Registration
		if reg, err = watch.Register(state, id, names); err == nil {
			return reg.Release
		}
	}
	printLine(stderr, "qm watch: note: this watch is not recorded as running: %v", err)
	return func() {}
}
