package launch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/paths"
)

// SetInfoLine puts text, inline markdown, under the row of tab id, when the
// row has no info line or shows the one qm wrote there last: any other is
// someone else's and is left alone. That line is kept per tab, in
// <state>/infolines/ID, replaced by rename. One lock, <state>/infolines.lock,
// puts the writers in turn and is never unlinked. agtermctl has no conditional
// set, so a line set in the instant between the read and the write is
// overwritten. ctx bounds the calls to agterm, not the wait for the lock: the
// caller's process ends that.
func (a Agterm) SetInfoLine(ctx context.Context, id, text string) error {
	if id == "" || strings.HasPrefix(id, ".") || filepath.Base(id) != id {
		return fmt.Errorf("agterm: info line: bad session id %q", id)
	}
	state, err := paths.StateDir()
	if err != nil {
		return fmt.Errorf("agterm: info line: %w", err)
	}
	dir := filepath.Join(state, "infolines")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("agterm: info line: %w", err)
	}
	lock, err := os.OpenFile(dir+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("agterm: info line: %w", err)
	}
	defer func() { _ = lock.Close() }() // closing releases it
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("agterm: info line: lock: %w", err)
	}

	path := filepath.Join(dir, id)
	wrote, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		sweepRowRecords(dir)
	}
	// Every window: the frontmost one's tree may not hold the tab.
	refs, _, err := a.allSessions(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(refs, func(s SessionRef) bool { return s.ID == id })
	if i < 0 {
		return fmt.Errorf("agterm: info line: tab %s not found", id)
	}
	if cur := refs[i].Info; cur == text || cur != "" && (!refs[i].InfoAsQM || cur != string(wrote)) {
		return nil
	}
	// Written before the call and put in place after it: a record that cannot
	// be written leaves the row alone, and a refused line is not recorded.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return fmt.Errorf("agterm: info line: %w", err)
	}
	defer func() { _ = os.Remove(tmp) }() // gone already once renamed
	if err := a.simple(ctx, "session info", "session", "info", "--markdown", text, "--target", id, "--json"); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("agterm: info line: %w", err)
	}
	return nil
}

// sweepRowRecords drops the records not written for tintMaxAge, so the folder
// stays bounded. The caller holds the lock.
func sweepRowRecords(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > tintMaxAge {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
