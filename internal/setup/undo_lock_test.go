package setup

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// qm init --undo checks the config and removes it under the lock qm mcp
// takes: while a qm mcp command holds it, undo waits; a config that changed
// meanwhile is kept, and undo says so.
func TestUndoTakesTheConfigLock(t *testing.T) {
	settings := env(t)
	runInit(t, settings, "", true)
	cfg := configPath(t)
	unlock, err := lockConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- Undo(context.Background(), Streams{In: strings.NewReader(""), Out: &out}, Options{SettingsPath: settings})
	}()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("undo finished while the lock was held: %v\n%s", err, out.String())
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := os.Stat(cfg); err != nil {
		unlock()
		t.Fatalf("the config went while the lock was held: %v", err)
	}
	// A qm mcp add commits while undo waits.
	writeFile(t, cfg, `{"mcp":{"tracker":{"connector":"https://t.example.com/mcp"}}}`+"\n")
	unlock()
	if err := <-done; err != nil {
		t.Fatalf("Undo: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Errorf("undo removed a config that changed after its check: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Kept: "+cfg+" (it changed while qm init --undo ran)") {
		t.Errorf("undo does not say why it kept the config:\n%s", out.String())
	}
}
