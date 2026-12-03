package setup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/providers"
)

// Undo is qm init --undo: it puts the status line back (asking when it was
// edited since init), removes the files init created and its record, and
// prints the /plugin uninstall command. The decision log stays.
func Undo(_ context.Context, s Streams, o Options) error {
	recPath, err := recordPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(recPath); errors.Is(err, fs.ErrNotExist) {
		say(s.Out, "Nothing to undo: %s not found\n", recPath)
		return nil
	}
	rec, err := readRecord()
	if err != nil {
		return err
	}
	cfgPath, _ := config.Path()
	// A config init created that cannot be read now is checked before undo
	// changes anything: undo stops, its record kept for a retry. Only a
	// missing config counts as removed already.
	if slices.Contains(rec.Created, cfgPath) {
		if _, err := readConfigOnce(cfgPath); err != nil {
			return err
		}
	}
	p := prompter{in: bufio.NewReader(s.In), out: s.Out, yes: o.Yes, term: terminalOf(s.In)}
	// The settings file init worked on, wherever Claude Code's folder is now.
	settingsPath := rec.SettingsPath
	if settingsPath == "" {
		if settingsPath, err = settingsFile(o); err != nil {
			return err
		}
	}

	if rec.StatusLineAfter != "" {
		if err := restoreStatusLine(p, settingsPath, rec); err != nil {
			return err
		}
	}

	// Which line init added first, and so whether it made the file or put
	// a line break before its line, depends on the runs: with both lines in
	// one file, the first removed carries neither, and the last one both.
	msgRec, launchRec := rec, rec
	if rec.MsgHookLine != "" && rec.HookLine != "" && rec.MsgHooksPath == rec.HooksPath {
		msgRec.MsgHookCreated, msgRec.MsgHookBefore = false, ""
		launchRec.HookCreated = rec.HookCreated || rec.MsgHookCreated
		if launchRec.HookBefore == "" {
			launchRec.HookBefore = rec.MsgHookBefore
		}
	}
	msgLeft := rec.MsgHookLine != "" && !removeHook(p, msgRec, messageHook)
	launchLeft := rec.HookLine != "" && !removeHook(p, launchRec, launchHook)
	hookLeft := msgLeft || launchLeft

	for _, path := range slices.Backward(rec.Created) {
		// Every created file but the config is a Claude Code settings file
		// (an earlier init may have run with another CLAUDE_CONFIG_DIR):
		// one that holds other settings now is kept.
		if path != cfgPath && !emptySettings(path) {
			say(s.Out, "Kept: %s (init created it; it now holds other settings)\n", path)
			continue
		}
		var seen []byte
		if path == cfgPath {
			if seen, err = readConfigOnce(path); err != nil {
				return err
			}
			if seen == nil {
				continue // gone already
			}
		}
		// Only the config has a hash, checked on the bytes read above.
		if path == cfgPath && rec.ConfigSHA256 != "" && configEdited(seen, rec.ConfigSHA256) &&
			!p.askOverEdit(path+" was edited since qm init. Remove it anyway?") {
			say(s.Out, "Kept: %s\n", path)
			continue
		}
		if path == cfgPath {
			if err := removeConfig(s, path, seen); err != nil {
				return err
			}
			continue
		}
		if err := os.Remove(path); err == nil {
			say(s.Out, "Removed: %s\n", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if hookLeft {
		// Kept for a later undo: the line is still in hooks.conf.
		kept := Record{SettingsPath: rec.SettingsPath, Time: rec.Time}
		// What a line that is gone owned passes to the one left.
		if launchLeft {
			kept.HooksPath, kept.HookLine, kept.HookBefore, kept.HookCreated = rec.HooksPath, rec.HookLine, launchRec.HookBefore, launchRec.HookCreated
		}
		if msgLeft {
			kept.MsgHooksPath, kept.MsgHookLine, kept.MsgHookBefore, kept.MsgHookCreated = rec.MsgHooksPath, rec.MsgHookLine, rec.MsgHookBefore, rec.MsgHookCreated
			if !launchLeft && rec.HooksPath == rec.MsgHooksPath {
				kept.MsgHookCreated = rec.HookCreated || rec.MsgHookCreated
				if kept.MsgHookBefore == "" {
					kept.MsgHookBefore = rec.HookBefore
				}
			}
		}
		if err := writeRecord(kept); err != nil {
			return err
		}
		say(s.Out, "The agterm hook line is still there: remove it by hand, or run qm init --undo again once its file can be written\n")
	} else {
		if err := os.Remove(recPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		_ = os.Remove(filepath.Dir(recPath)) // only when init left it empty
	}

	say(s.Out, "\nInside Claude Code, run:\n  %s\n", pluginUninstall)
	if log, err := declog.Path(); err == nil {
		say(s.Out, "The decision log is kept: %s\n", log)
	}
	return nil
}

// readConfigOnce is the config at path as undo reads it: a regular file,
// read bounded; nil, with no error, when it is gone. Any other error says
// undo stopped and kept its record, so qm init --undo can run again.
func readConfigOnce(path string) ([]byte, error) {
	b, err := config.ReadRegular(path, config.MaxReadFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("the config %s cannot be read (%w), so qm init --undo stopped and kept its record: fix it, then run qm init --undo again", path, err)
	case b == nil:
		return []byte{}, nil
	}
	return b, nil
}

// removeConfig removes the config at path under the lock qm mcp and qm
// init take for their change of it, and only while it still holds seen, what
// undo checked (and the user confirmed): a config a qm mcp command changed
// since is kept, and undo says so.
func removeConfig(s Streams, path string, seen []byte) error {
	unlock, err := lockConfig(path)
	if err != nil {
		return err
	}
	defer unlock()
	now, err := readConfigOnce(path)
	switch {
	case err != nil:
		return err
	case now == nil:
		return nil
	case !bytes.Equal(now, seen):
		say(s.Out, "Kept: %s (it changed while qm init --undo ran)\n", path)
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	say(s.Out, "Removed: %s\n", path)
	return nil
}

// restoreStatusLine puts back the status line init replaced. When the
// settings file is still exactly what init made of the backup, the backup is
// copied back byte for byte; when only the command is still init's, the
// command is put back; otherwise the user is shown both and asked.
func restoreStatusLine(p prompter, path string, rec Record) error {
	settings, existed, err := readSettings(path)
	if err != nil {
		return err
	}
	if !existed {
		say(p.out, "Status line: %s is gone; nothing to restore\n", path)
		return nil
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	var backup []byte
	if rec.SettingsBackup != "" {
		if backup, err = os.ReadFile(rec.SettingsBackup); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if backup != nil {
		if wrapped, _, changed := wrapStatusLine(backup, wrapperPrefix(settings)); changed && bytes.Equal(wrapped, settings) {
			if err := writeFileAtomic(path, backup, mode); err != nil {
				return err
			}
			say(p.out, "Status line: restored %s from %s\n", path, rec.SettingsBackup)
			return removeBackup(p, rec.SettingsBackup)
		}
	}

	before := "(none)"
	if rec.StatusLineBefore != nil {
		before = *rec.StatusLineBefore
	}
	cur, ok := statusLineCommand(settings)
	if !ok || cur != rec.StatusLineAfter {
		now := "(none)"
		if ok {
			now = cur
		}
		say(p.out, "Status line was edited since qm init:\n  now:          %s\n  init wrote:   %s\n  before init:  %s\n", now, rec.StatusLineAfter, before)
		if !p.askOverEdit("Put back the status line from before init?") {
			say(p.out, "Status line: kept your edit; before init it was: %s\n", before)
			if rec.SettingsBackup != "" {
				say(p.out, "Backup kept: %s\n", rec.SettingsBackup)
			}
			return nil
		}
	}
	updated, err := setStatusLine(settings, rec.StatusLineBefore)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, updated, mode); err != nil {
		return err
	}
	say(p.out, "Status line: put back to %s\n", before)
	if rec.SettingsBackup != "" {
		return removeBackup(p, rec.SettingsBackup)
	}
	return nil
}

func removeBackup(p prompter, path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	say(p.out, "Removed: %s\n", path)
	return nil
}

// configEdited reports whether seen, the config as undo read it, no longer
// has the hash init recorded.
func configEdited(seen []byte, hash string) bool {
	return sha(seen) != hash
}

// emptySettings reports whether the settings file is missing or holds an
// object with no members.
func emptySettings(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	o, err := topObject(b)
	return err == nil && len(o.members) == 0
}

// wrapperPrefix is the "<qm> statusline" the status line of settings runs
// (whichever qm a repoint named); this qm's own when it is not a wrapper.
func wrapperPrefix(settings []byte) string {
	if cmd, ok := statusLineCommand(settings); ok {
		if path, _, ok := providers.ParseWrapper(cmd); ok {
			return shellWord(path) + " statusline"
		}
	}
	return qmStatusLine()
}
