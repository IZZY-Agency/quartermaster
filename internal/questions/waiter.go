package questions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// A worker's qm questions wait holds a lock file of its asker's in the
// project's questions folder while it runs (#186), so the worker's stop gate
// can tell that its questions are waited for.

// waiterPath is asker's waiter lock in dir.
func waiterPath(dir, asker string) string { return filepath.Join(dir, ".wait-"+asker+".lock") }

// ErrWaiterRuns refuses a second waiter for the same asker.
var ErrWaiterRuns = errors.New("a qm questions wait of this worker already runs")

// WaiterBound is how long HoldWaiter waits for a lock someone holds.
// It outlasts a look of a wait (2s), so an orphan has seen its session gone
// and let go before a new wait gives up.
var WaiterBound = 3 * time.Second

// HoldWaiter takes asker's waiter lock: ErrWaiterRuns when another waiter
// holds it past WaiterBound. release frees it.
func HoldWaiter(project, asker string) (release func(), err error) {
	if !ValidAsker(asker) {
		return nil, fmt.Errorf("bad session name %q", asker)
	}
	dir, err := EnsureDir(project)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(waiterPath(dir, asker), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	// A probe (WaiterRuns) holds the lock for a moment: it is waited out,
	// up to WaiterBound; a waiter holds it for good.
	end := time.Now().Add(WaiterBound)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, fmt.Errorf("waiter lock: %w", err)
		}
		if time.Now().After(end) {
			_ = f.Close()
			return nil, ErrWaiterRuns
		}
		time.Sleep(20 * time.Millisecond)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// WaiterRuns says whether a waiter of asker holds its lock. Any failure to
// tell reads as none.
func WaiterRuns(project, asker string) bool {
	if !ValidAsker(asker) {
		return false
	}
	dir, err := Dir(project)
	if err != nil {
		return false
	}
	f, err := os.OpenFile(waiterPath(dir, asker), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}
