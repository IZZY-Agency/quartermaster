package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// copyInPlace replaces the file at path with a byte-identical copy, a new
// file with the old one's bytes, mode and modification time.
func copyInPlace(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(from); err != nil {
		t.Fatal(err)
	}
	// Another file holds the old inode, so the copy cannot be given it again.
	hold := filepath.Join(t.TempDir(), "hold")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, fi.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(to, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
}

// The ownership record names the file qm made, not only its bytes: a
// byte-identical copy put in its place is the user's, and kept.
func TestMCPRemoveKeepsAByteIdenticalCopy(t *testing.T) {
	cfg := mcpIsolate(t)
	own := addTracker(t)
	copyInPlace(t, own, own)
	var out bytes.Buffer
	if err := MCPRemove("tracker", &out); err != nil {
		t.Fatalf("MCPRemove: %v", err)
	}
	if !exists(t, own) {
		t.Errorf("a copy of the file qm wrote was deleted as qm's:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "kept its file") {
		t.Errorf("remove does not say it kept the file:\n%s", out.String())
	}
	if entry(t, cfg, "tracker") != nil {
		t.Error("the entry stayed in the catalogue")
	}
}

// An interrupted remove's set-aside file is deleted only while it is the
// file qm set aside.
func TestMCPFinishRemoveKeepsACopy(t *testing.T) {
	mcpIsolate(t)
	own := addTracker(t)
	staged := filepath.Join(qmDir(t), stagedName("tracker"))
	copyInPlace(t, own, staged)
	f, err := openMCPFolder(false)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	if f.finishRemove("tracker") {
		t.Error("finishRemove reports it deleted a copy")
	}
	if !exists(t, staged) {
		t.Error("finishRemove deleted a copy of the file qm set aside")
	}
}

// removeOwnFile's set-aside result for tracker, with the config at cfg.
func setAside(t *testing.T, cfg string) removal {
	t.Helper()
	m := readCfgMap(t, cfg)
	rest := maps.Clone(m["mcp"].(map[string]any))
	delete(rest, "tracker")
	own := filepath.Join(qmDir(t), "tracker.json")
	rm, err := removeOwnFile("tracker", own, rest, m)
	if err != nil || rm.undo == nil {
		t.Fatalf("removeOwnFile: %v (%+v)", err, rm)
	}
	return rm
}

// The set-aside file is checked again before it is deleted: a copy put in
// its place since is kept.
func TestMCPRemoveCommitKeepsAReplacedStagedFile(t *testing.T) {
	cfg := mcpIsolate(t)
	addTracker(t)
	rm := setAside(t, cfg)
	staged := filepath.Join(qmDir(t), stagedName("tracker"))
	copyInPlace(t, staged, staged)
	said := rm.commit()
	if !exists(t, staged) {
		t.Error("the commit deleted a file put in place of the one qm set aside")
	}
	if !strings.Contains(said, staged) {
		t.Errorf("the commit does not name the file it kept: %q", said)
	}
}

// A rollback never replaces a file put at the path since: both are kept,
// and the error names both.
func TestMCPRemoveUndoKeepsARecreatedFile(t *testing.T) {
	cfg := mcpIsolate(t)
	own := addTracker(t)
	rm := setAside(t, cfg)
	writeCfg(t, own, "{\"mcpServers\":{\"mine\":{\"type\":\"http\",\"url\":\"https://mine.example.com/mcp\"}}}\n")
	err := rm.undo()
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("undo over a recreated file: %v, want fs.ErrExist", err)
	}
	if b, _ := os.ReadFile(own); !strings.Contains(string(b), "mine") {
		t.Errorf("undo replaced the file recreated at %s", own)
	}
	if !exists(t, filepath.Join(qmDir(t), stagedName("tracker"))) {
		t.Error("undo lost the set-aside file")
	}
}

// One limit for the files qm writes and the ones it reads back: a
// definition that would make a larger file is refused, and none is left.
func TestMCPAddRefusesAFileOverTheLimit(t *testing.T) {
	mcpIsolate(t)
	state := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")
	big, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"big": map[string]any{
		"type": "stdio", "command": "big-server", "env": map[string]string{"PAD": strings.Repeat("a", maxServerFile)},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	writeCfg(t, state, string(big))
	var out bytes.Buffer
	err = MCPAdd(MCPAddRequest{Name: "big", FromClaude: "big"}, &out)
	if err == nil {
		t.Fatalf("MCPAdd took a definition of over %d bytes:\n%s", maxServerFile, out.String())
	}
	if exists(t, filepath.Join(qmDir(t), "big.json")) {
		t.Error("a refused add left its file")
	}
}

// qm mcp list says where an interrupted remove left a file, and which
// command finishes it, before and after its config was saved.
func TestMCPListShowsAnInterruptedRemove(t *testing.T) {
	cfg := mcpIsolate(t)
	own := addTracker(t)
	staged := filepath.Join(qmDir(t), stagedName("tracker"))
	if err := os.Rename(own, staged); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"before the save", "after the save"} {
		if step == "after the save" {
			writeCfg(t, cfg, "{}\n")
		}
		var out bytes.Buffer
		_ = MCPList(&out)
		if !strings.Contains(out.String(), staged) || !strings.Contains(out.String(), "qm mcp remove tracker") {
			t.Errorf("%s: list does not show the set-aside file and its command:\n%s", step, out.String())
		}
	}
}

// The login hint reads Claude Code's state as a regular file: a FIFO there
// does not stop qm mcp add.
func TestMCPAddHintSkipsAFIFO(t *testing.T) {
	mcpIsolate(t)
	state := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(state, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("MCPAdd: %v", err)
		}
	case <-time.After(3 * time.Second):
		// Unblock the reader so the test binary can end.
		if w, err := os.OpenFile(state, os.O_WRONLY, 0); err == nil {
			_ = w.Close()
		}
		t.Fatal("qm mcp add waited on a FIFO at Claude Code's state file")
	}
}

// Undo keeps its record when the config cannot be read for a moment, so it
// can run again; only a missing config counts as removed.
func TestUndoKeepsItsRecordWhenTheConfigCannotBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of mode 0")
	}
	settings := env(t)
	runInit(t, settings, "", true)
	cfg := configPath(t)
	rec := recordPathT(t)
	if err := os.Chmod(cfg, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfg, 0o600) })
	var out bytes.Buffer
	err := Undo(context.Background(), Streams{In: strings.NewReader(""), Out: &out}, Options{SettingsPath: settings, Yes: true})
	if err == nil {
		t.Errorf("undo succeeded on a config it cannot read:\n%s", out.String())
	}
	if _, err := os.Stat(rec); err != nil {
		t.Errorf("undo dropped its record though the config is still there: %v", err)
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Errorf("the config went: %v", err)
	}
}

// A set-aside file that is not the one qm moved there is shown as kept,
// not as something qm mcp remove finishes.
func TestMCPListShowsAStagedCopyAsKept(t *testing.T) {
	cfg := mcpIsolate(t)
	own := addTracker(t)
	staged := filepath.Join(qmDir(t), stagedName("tracker"))
	copyInPlace(t, own, staged)
	writeCfg(t, cfg, "{}\n")
	var out bytes.Buffer
	_ = MCPList(&out)
	if !strings.Contains(out.String(), staged) || strings.Contains(out.String(), "qm mcp remove tracker finishes it") {
		t.Errorf("list does not show the copy as one qm keeps:\n%s", out.String())
	}
}
