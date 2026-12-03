package claudecode

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A FIFO in place of Claude Code's state file is an error at once.
func TestReadTrustRefusesAFIFO(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".claude.json")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skip("no FIFO here:", err)
	}
	done := make(chan error, 1)
	go func() { _, err := ReadTrust(p); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("ReadTrust: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadTrust blocked on a FIFO")
	}
}
