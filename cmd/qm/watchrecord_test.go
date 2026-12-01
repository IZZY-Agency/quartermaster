package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/hooks"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// qm watch holds its record while it runs and frees it when it ends.
func TestWatchRecordsThatItRuns(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w")
	liveWorker(t)
	turnHook(t, "turn-start", "UserPromptSubmit")
	state, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	var seen []watch.Running
	fakeClock(t, func(n int) {
		if n == 1 {
			seen, _ = watch.ActiveWatches(state, p.ID)
		}
		if n == 2 {
			turnHook(t, "turn-stop", "Stop")
		}
	})
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--silent", "100000h", "--interval", "1s", "w"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if len(seen) != 1 || seen[0].PID != os.Getpid() || len(seen[0].Names) != 1 || seen[0].Names[0] != "w" {
		t.Fatalf("record while it ran: %+v", seen)
	}
	if after, _ := watch.ActiveWatches(state, p.ID); len(after) != 0 {
		t.Fatalf("record after it ended: %+v", after)
	}
}

// The gate, end to end: the real reading of the workers, the real records.
func TestWatchGateSeesTheWatch(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w")
	liveWorker(t)
	turnHook(t, "turn-start", "UserPromptSubmit")
	t.Setenv("QM_PROJECT_ID", p.ID)
	stop := func() []byte {
		b, err := json.Marshal(map[string]any{"session_id": upCoordID, "hook_event_name": "Stop", "cwd": m.root})
		if err != nil {
			t.Fatal(err)
		}
		return hooks.Handle("watch-gate", bytes.NewReader(b), config.Defaults())
	}
	out := stop()
	if !strings.Contains(string(out), `"block"`) || !strings.Contains(string(out), "1 worker runs") {
		t.Fatalf("no watch: got %s, want a block", out)
	}
	state, _ := paths.StateDir()
	reg, err := watch.Register(state, p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := stop(); len(out) != 0 {
		t.Fatalf("with a watch: got %s, want pass", out)
	}
	reg.Release()
	if out := stop(); !strings.Contains(string(out), `"block"`) {
		t.Fatalf("watch ended: got %s, want a block", out)
	}
}
