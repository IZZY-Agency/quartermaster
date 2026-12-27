package hooks

// A worker's scratchpad folder is recorded so that qm can remove it with the
// worker (internal/up/scratch.go empties it). The record is a file of its own beside the
// session's state, written after the hook has answered and without a lock: a
// cleanup never stands in a rule's way, and shares neither the rules' file nor
// their deadline. The sweep of the sessions' folder (sweepOld) takes it
// stateAge after it was written; a later hook of the session writes it again.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
)

const (
	// scratchWait bounds the wait for the record: Claude Code takes the
	// answer only once qm has exited.
	scratchWait = time.Second
	// maxScratchRecord bounds what is read of a record, far above any path.
	maxScratchRecord = 4 << 10
)

// Serve is qm hook: it writes hook name's answer to the input on stdin to
// stdout (Handle), and only then records a worker's scratchpad.
func Serve(name string, stdin io.Reader, stdout io.Writer, cfg config.Config) {
	out, in := answer(name, stdin, cfg)
	if len(out) > 0 {
		_, _ = fmt.Fprintln(stdout, string(out))
	}
	recordScratch(in, cfg)
}

// recordScratch records the scratchpad folder the input of a worker's hook
// names, unless worker.scratch_cleanup is off. A failure is silent: a later
// hook tries again while there is no record.
func recordScratch(in Input, cfg config.Config) {
	dir := in.scratchpad()
	if dir == "" || os.Getenv("QM_ROLE") != "worker" || !cfg.ScratchCleanup() {
		return
	}
	store := storeScratch
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }()
		_ = store(in.SessionID, dir)
	}()
	select {
	case <-done:
	case <-time.After(scratchWait):
	}
}

// storeScratch is writeScratch; tests replace it.
var storeScratch = writeScratch

// beforeScratchPublish runs between the writing of a record and its
// publishing; tests use it.
var beforeScratchPublish = func() {}

// writeScratch writes dir as session sid's record, unless it has one. The
// record is written whole under another name and linked to its own, which
// replaces nothing: of two hooks the first one's record stays.
func writeScratch(sid, dir string) error {
	path, err := scratchPath(sid)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return err // recorded already, or not to be told
	}
	folder := filepath.Dir(path)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(folder, filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	_, err = f.WriteString(dir)
	if err = errors.Join(err, f.Close()); err == nil {
		beforeScratchPublish()
		if err = os.Link(f.Name(), path); errors.Is(err, fs.ErrExist) {
			err = nil
		}
	}
	_ = os.Remove(f.Name())
	return err
}

// scratchPath is the file of session sid's record.
func scratchPath(sid string) (string, error) {
	if !sessionIDPattern.MatchString(sid) {
		return "", fmt.Errorf("scratchpad record: bad session id %q", sid)
	}
	dir, err := paths.StateDir()
	if err != nil {
		return "", fmt.Errorf("scratchpad record: %w", err)
	}
	return filepath.Join(dir, "sessions", sid+".scratch"), nil
}

// RecordedScratch is the scratchpad folder recorded for session sid, "" when
// none is. The record is opened without following a link and without
// blocking: what is no regular file of at most maxScratchRecord bytes, or
// cannot be read, is an error.
func RecordedScratch(sid string) (string, error) {
	if sid == "" {
		return "", nil
	}
	path, err := scratchPath(sid)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("scratchpad record: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("scratchpad record: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("scratchpad record: %s is not a regular file", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxScratchRecord+1))
	switch {
	case err != nil:
		return "", fmt.Errorf("scratchpad record: %w", err)
	case len(b) == 0:
		return "", fmt.Errorf("scratchpad record: %s is empty", path)
	case len(b) > maxScratchRecord:
		return "", fmt.Errorf("scratchpad record: %s is larger than 4 KiB", path)
	}
	return string(b), nil
}

// ScratchSessions are the sessions that have a scratchpad record.
func ScratchSessions() ([]string, error) {
	state, err := paths.StateDir()
	if err != nil {
		return nil, fmt.Errorf("scratchpad records: %w", err)
	}
	entries, err := os.ReadDir(filepath.Join(state, "sessions"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("scratchpad records: %w", err)
	}
	var out []string
	for _, e := range entries {
		if sid, ok := strings.CutSuffix(e.Name(), ".scratch"); ok && sessionIDPattern.MatchString(sid) {
			out = append(out, sid)
		}
	}
	return out, nil
}
