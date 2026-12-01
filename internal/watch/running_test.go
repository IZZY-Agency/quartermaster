package watch

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRegisterHoldsTheRecordWhileTheWatchRuns(t *testing.T) {
	state := t.TempDir()
	reg, err := Register(state, "proj", []string{"alpha"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ActiveWatches(state, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].PID != os.Getpid() || len(got[0].Names) != 1 || got[0].Names[0] != "alpha" {
		t.Fatalf("active = %+v", got)
	}
	reg.Release()
	got, err = ActiveWatches(state, "proj")
	if err != nil || len(got) != 0 {
		t.Fatalf("after release: %+v, %v", got, err)
	}
}

func TestTwoWatchesAtOnce(t *testing.T) {
	state := t.TempDir()
	a, err := Register(state, "proj", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Register(state, "proj", []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := Register(state, "other", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	got, _ := ActiveWatches(state, "proj")
	if len(got) != 2 {
		t.Fatalf("two watches: %+v", got)
	}
	a.Release()
	got, _ = ActiveWatches(state, "proj")
	if len(got) != 1 || got[0].Names[0] != "x" {
		t.Fatalf("one left: %+v", got)
	}
	b.Release()
	if got, _ := ActiveWatches(state, "proj"); len(got) != 0 {
		t.Fatalf("none left: %+v", got)
	}
	if got, _ := ActiveWatches(state, "other"); len(got) != 1 {
		t.Fatalf("another project's watch: %+v", got)
	}
}

// A watch that is killed leaves its file but not its lock: it is not running.
func TestKilledWatchIsNotRunning(t *testing.T) {
	if os.Getenv("QM_TEST_HOLD_WATCH") != "" {
		reg, err := Register(os.Getenv("QM_TEST_STATE"), "proj", nil)
		if err != nil {
			os.Exit(3)
		}
		_ = reg
		_, _ = os.Stdout.WriteString("ready\n")
		time.Sleep(time.Minute)
		return
	}
	state := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestKilledWatchIsNotRunning$")
	cmd.Env = append(os.Environ(), "QM_TEST_HOLD_WATCH=1", "QM_TEST_STATE="+state)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	buf := make([]byte, 6)
	if _, err := out.Read(buf); err != nil || string(buf) != "ready\n" {
		t.Fatalf("child: %q %v", buf, err)
	}
	got, err := ActiveWatches(state, "proj")
	if err != nil || len(got) != 1 || got[0].PID != cmd.Process.Pid {
		t.Fatalf("while it runs: %+v, %v", got, err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	got, err = ActiveWatches(state, "proj")
	if err != nil || len(got) != 0 {
		t.Fatalf("after the kill: %+v, %v", got, err)
	}
	// The stale file was swept by the reader.
	files, _ := filepath.Glob(filepath.Join(state, "watch", "running", "proj", "*"))
	if len(files) != 0 {
		t.Fatalf("stale files left: %v", files)
	}
}

func TestActiveWatchesIgnoresJunk(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(state, "watch", "running", "proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ActiveWatches(state, "proj"); err != nil || len(got) != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, err := ActiveWatches(state, "none"); err != nil || len(got) != 0 {
		t.Fatalf("no folder: %+v, %v", got, err)
	}
	if _, err := Register(state, "../x", nil); err == nil {
		t.Fatal("a project id with a slash must be refused")
	}
}

func TestCovers(t *testing.T) {
	prefixes := []string{"shop"}
	row := Row{Name: "shop-alpha", Base: "alpha"}
	cases := []struct {
		names []string
		want  bool
	}{
		{nil, true},
		{[]string{"shop-alpha"}, true},
		{[]string{"alpha"}, true},
		{[]string{"beta"}, false},
		{[]string{"beta", "alpha"}, true},
	}
	for _, c := range cases {
		if got := (Running{Names: c.names}).Covers(row, prefixes); got != c.want {
			t.Errorf("names %v: %v", c.names, got)
		}
	}
	// Without a recorded base name, a bare name means PREFIX-name.
	if !(Running{Names: []string{"gamma"}}).Covers(Row{Name: "shop-gamma"}, prefixes) {
		t.Error("prefix + bare name")
	}
}

func TestAwaited(t *testing.T) {
	rows := []Row{{State: Working}, {State: Waiting}, {State: Silent}, {State: Stopped}, {State: Gone}, {State: Unknown}}
	if got := Awaited(rows); len(got) != 3 {
		t.Fatalf("awaited = %+v", got)
	}
}

// A FIFO named like a record must not block a reader.
func TestActiveWatchesSkipsNonRegularFiles(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(state, "watch", "running", "proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "x.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if got, err := ActiveWatches(state, "proj"); err != nil || len(got) != 0 {
			t.Errorf("%+v, %v", got, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ActiveWatches blocked on a FIFO")
	}
}
