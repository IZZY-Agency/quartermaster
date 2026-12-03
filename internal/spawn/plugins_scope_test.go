package spawn

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The plugins a worker's session would load are read where Claude Code
// reads them for the worker's folder: its shared settings there, and the
// local ones there and at the repository's root; a plugin enabled only in
// a sub-folder is in the list, so it is switched off for the worker unless
// kept.
func TestEnabledPluginsReadsTheWorkersFolder(t *testing.T) {
	hermetic(t)
	repo := t.TempDir()
	sub := filepath.Join(repo, "a", "b")
	mkdir(t, sub)
	write(t, filepath.Join(sub, ".claude", "settings.json"), `{"enabledPlugins":{"sub-shared@m":true}}`)
	write(t, filepath.Join(sub, ".claude", "settings.local.json"), `{"enabledPlugins":{"sub-local@m":true}}`)
	write(t, filepath.Join(repo, ".claude", "settings.local.json"), `{"enabledPlugins":{"root-local@m":true}}`)
	write(t, filepath.Join(repo, ".claude", "settings.json"), `{"enabledPlugins":{"root-shared@m":true}}`)
	got, err := EnabledPlugins(sub, repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"sub-shared@m", "sub-local@m", "root-local@m", "root-shared@m"} {
		if !got[k] {
			t.Errorf("%s not read: %v", k, got)
		}
	}
	// A FIFO where a settings file should be is an error at once.
	fifo := filepath.Join(sub, ".claude", "settings.local.json")
	if err := syscall.Unlink(fifo); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no FIFO here:", err)
	}
	done := make(chan error, 1)
	go func() { _, err := EnabledPlugins(sub, repo); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("FIFO: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("EnabledPlugins blocked on a FIFO")
	}
}
