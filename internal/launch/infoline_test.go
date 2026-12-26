package launch

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// infoFake is an agterm whose tabs hold info lines; wrote, when set, runs
// after a line was written and before the call returns.
type infoFake struct {
	mu    sync.Mutex
	lines map[string]string
	wrote func(text string)
}

func (f *infoFake) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.mu.Lock()
	var result any
	after := func() {}
	switch {
	case args[0] == "tree":
		sessions := []any{}
		for id, line := range f.lines {
			sessions = append(sessions, map[string]any{"id": id, "name": id, "info": line, "infoMarkdown": line != ""})
		}
		result = map[string]any{"tree": map[string]any{"workspaces": []any{map[string]any{"id": "ws", "sessions": sessions}}}}
	case args[0] == "session" && args[1] == "info":
		// session info --markdown TEXT --target ID --json
		f.lines[args[5]] = args[3]
		if f.wrote != nil {
			wrote, text := f.wrote, args[3]
			after = func() { wrote(text) }
		}
	default: // no window list: the frontmost tree is read
		f.mu.Unlock()
		return nil, context.Canceled
	}
	b, err := json.Marshal(map[string]any{"ok": true, "result": result})
	f.mu.Unlock()
	after()
	return b, err
}

func infoSetup(t *testing.T, tabs ...string) (*infoFake, Agterm, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	f := &infoFake{lines: map[string]string{}}
	for _, id := range tabs {
		f.lines[id] = ""
	}
	return f, Agterm{Bin: "agtermctl", Run: f.run}, filepath.Join(dir, "quartermaster", "infolines")
}

// Two updates at once take their turns: each record holds what its row shows,
// so the next update still finds the line qm's.
func TestSetInfoLineAtOnce(t *testing.T) {
	for name, second := range map[string]string{"one tab": "tab-1", "two tabs": "tab-2"} {
		t.Run(name, func(t *testing.T) {
			f, a, dir := infoSetup(t, "tab-1", "tab-2")
			done := make(chan error, 1)
			var once sync.Once
			f.wrote = func(string) {
				once.Do(func() {
					go func() { done <- a.SetInfoLine(t.Context(), second, "b") }()
					// The second runs now, unless it waits for this one.
					select {
					case err := <-done:
						done <- err
					case <-time.After(200 * time.Millisecond):
					}
				})
			}
			if err := a.SetInfoLine(t.Context(), "tab-1", "a"); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"tab-1", second} {
				b, err := os.ReadFile(filepath.Join(dir, id))
				if err != nil || string(b) != f.lines[id] {
					t.Errorf("%s: record %q, %v; the row shows %q", id, b, err, f.lines[id])
				}
			}
		})
	}
}

// A record that cannot be replaced leaves no temporary file behind.
func TestSetInfoLineFailedReplace(t *testing.T) {
	_, a, dir := infoSetup(t, "tab-1")
	if err := os.MkdirAll(filepath.Join(dir, "tab-1", "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.SetInfoLine(t.Context(), "tab-1", "a"); err == nil {
		t.Fatal("no error")
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 1 {
		t.Errorf("files %v, %v, want only what was in the way", left, err)
	}
}

// A new tab's first update drops what has not been written for tintMaxAge.
func TestSetInfoLineSweepsOldRecords(t *testing.T) {
	_, a, dir := infoSetup(t, "tab-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-tintMaxAge - time.Hour)
	for name, aged := range map[string]bool{"gone": true, "gone.tmp": true, "kept": false} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if aged {
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := a.SetInfoLine(t.Context(), "tab-1", "a"); err != nil {
		t.Fatal(err)
	}
	for name, stays := range map[string]bool{"gone": false, "gone.tmp": false, "kept": true, "tab-1": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != stays {
			t.Errorf("%s: %v, want it to stay = %v", name, err, stays)
		}
	}
}

func TestSetInfoLineBadID(t *testing.T) {
	_, a, _ := infoSetup(t)
	for _, id := range []string{"", ".", "..", "a/b"} {
		if err := a.SetInfoLine(t.Context(), id, "a"); err == nil {
			t.Errorf("%q: no error", id)
		}
	}
}
