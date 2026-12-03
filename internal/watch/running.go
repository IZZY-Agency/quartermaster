package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A running watch leaves a record other processes can test: a file of its own
// under <state>/watch/running/<project id>/, holding what it watches, with an
// exclusive advisory lock the watch keeps for its whole life. The operating
// system drops the lock when the process ends, however it ends, so a record
// whose lock is free is a dead watch's, never a running one's. Two watches at
// once (a project watch and a watch of some names) each have a file.
//
// The file is written under a temporary name, locked, and only then given its
// visible name (a hard link, which never replaces another record), so a reader never meets a visible file whose watch has not
// locked it yet.

// Running is the record of one running watch.
type Running struct {
	Project string `json:"project"`
	PID     int    `json:"pid"`
	// Names are the workers the watch was asked for, as given; none means every
	// unfinished worker of the project.
	Names   []string  `json:"names,omitempty"`
	Started time.Time `json:"started"`
}

// Registration is a running watch's held record.
type Registration struct {
	file *os.File
	path string
}

// runningDir is where the records of a project's watches are.
func runningDir(stateDir, project string) (string, error) {
	if project == "" || project == "." || project == ".." || strings.ContainsAny(project, `/\`+"\x00") {
		return "", fmt.Errorf("watch record: bad project id %q", project)
	}
	if stateDir == "" {
		return "", errors.New("watch record: no state folder")
	}
	return filepath.Join(stateDir, "watch", "running", project), nil
}

// Register records that a watch of project (of names, none: every worker) runs,
// and holds the record's lock until Release or the end of the process. It also
// sweeps the records of dead watches.
func Register(stateDir, project string, names []string) (*Registration, error) {
	dir, err := runningDir(stateDir, project)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Registration, error) {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fail(err)
	}
	b, err := json.Marshal(Running{Project: project, PID: os.Getpid(), Names: slices.Clone(names), Started: time.Now().UTC()})
	if err != nil {
		return fail(err)
	}
	if _, err := f.Write(b); err != nil {
		return fail(err)
	}
	final := filepath.Join(dir, strings.TrimPrefix(filepath.Base(f.Name()), ".tmp-")+".json")
	// A hard link fails when the name is taken, where a rename would replace
	// another watch's live record.
	if err := os.Link(f.Name(), final); err != nil {
		return fail(err)
	}
	_ = os.Remove(f.Name())
	_, _ = ActiveWatches(stateDir, project) // sweeps the dead ones
	return &Registration{file: f, path: final}, nil
}

// Release removes the record and drops the lock. It is safe to call twice.
func (r *Registration) Release() {
	if r == nil || r.file == nil {
		return
	}
	_ = os.Remove(r.path)
	_ = r.file.Close()
	r.file = nil
}

// ActiveWatches lists the running watches of project. A record whose lock is
// free belongs to a watch that is gone: it is not listed and is removed. An
// unreadable record is not listed. A project with no records has no watches.
func ActiveWatches(stateDir, project string) ([]Running, error) {
	dir, err := runningDir(stateDir, project)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Running
	for _, e := range entries {
		// Only regular files: opening a FIFO would block the reader.
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
		if err != nil {
			continue
		}
		lockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		for errors.Is(lockErr, syscall.EINTR) {
			lockErr = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		}
		switch {
		case lockErr == nil:
			// Nobody holds it: the watch is gone.
			_ = os.Remove(path)
			_ = f.Close()
			continue
		case !errors.Is(lockErr, syscall.EWOULDBLOCK):
			// The lock cannot be tested here: no proof the watch runs.
			_ = f.Close()
			continue
		}
		var r Running
		b, rerr := readAll(f)
		_ = f.Close()
		if rerr != nil || json.Unmarshal(b, &r) != nil {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

func readAll(f *os.File) ([]byte, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() > 1<<20 {
		return nil, errors.New("watch record too large")
	}
	b := make([]byte, fi.Size())
	n, err := f.ReadAt(b, 0)
	if err != nil && n != len(b) {
		return nil, err
	}
	return b[:n], nil
}

// Covers says whether the watch waits for row: it watches every worker, or one
// of its names is the worker's name, the name it was spawned with, or the bare
// name of a worker with one of the project's prefixes (as qm watch reads a
// name).
func (r Running) Covers(row Row, prefixes []string) bool {
	if len(r.Names) == 0 {
		return true
	}
	return slices.ContainsFunc(r.Names, func(n string) bool {
		if n == row.Name || (row.Base != "" && n == row.Base) {
			return true
		}
		return row.Base == "" && slices.ContainsFunc(prefixes, func(p string) bool { return row.Name == p+"-"+n })
	})
}

// Awaited is the rows a watch would wait for: the workers that work, wait for
// a task of their own, or are silent. A stopped or gone worker is an event, not
// something to wait for, and an unknown state (no process list) is no worker to
// count on.
func Awaited(rows []Row) []Row {
	var out []Row
	for _, r := range rows {
		switch r.State {
		case Working, Waiting, LongWait, Silent:
			out = append(out, r)
		}
	}
	return out
}
