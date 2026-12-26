package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// stoppedRun runs qm with a test's end in place of the exit of the stop: the
// command's goroutine ends there, as the process would. It fails unless qm
// stopped, once, with status 1, and returns what it printed to stderr.
func stoppedRun(t *testing.T, args ...string) string {
	t.Helper()
	var codes []int
	swap(t, &stopExit, func(code int) {
		codes = append(codes, code)
		runtime.Goexit()
	})
	var out, errb bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		code := run(args, &out, &errb)
		t.Errorf("qm %s was not stopped, exit %d:\n%s%s", strings.Join(args, " "), code, out.String(), errb.String())
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("qm %s did not end", strings.Join(args, " "))
	}
	if !slices.Equal(codes, []int{1}) {
		t.Errorf("qm %s: exits %v, want one of status 1", strings.Join(args, " "), codes)
	}
	if launch.OnSilentTmux != nil {
		t.Errorf("qm %s: the stop is still set after the command", strings.Join(args, " "))
	}
	return errb.String()
}

// saidStopped fails unless stderr holds the stop's line, once.
func saidStopped(t *testing.T, stderr, command, noAnswer string) {
	t.Helper()
	want := command + ": " + noAnswer + "; qm stopped here: a window it was opening or closing in that call may or may not have opened or closed, and nothing after it was done. When it answers again, look at the windows tmux shows (tmux list-windows -a) before you run qm again: a window that did open runs its session.\n"
	if strings.Count(stderr, want) != 1 || strings.Count(stderr, "did not answer") != 1 {
		t.Errorf("stderr:\n%s\nwant once:\n%s", stderr, want)
	}
}

// stateFiles is every file of qm's state, by its path in it.
func stateFiles(t *testing.T) map[string]string {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster")
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if path == dir && errors.Is(err, fs.ErrNotExist) {
			return nil // no state yet
		}
		if err != nil || e.IsDir() || strings.HasSuffix(path, ".lock") {
			return err
		}
		b, err := os.ReadFile(path)
		files[strings.TrimPrefix(path, dir+"/")] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

const tmuxNoAnswer = "tmux did not answer in 0.05 s"

// silentTmux swaps in a tmux that answers only what answers names, by command,
// over a project whose coordinator and one worker are recorded in its windows.
// calls are the commands it got.
func silentTmux(t *testing.T, answers map[string]func() string) (m *upMachine, calls *[]string) {
	t.Helper()
	m, p := downed(t)
	p.Sessions = map[string]launch.SessionRef{
		upCoordID:  {Launcher: "tmux", ID: "@1", Name: "proj-coord"},
		upWorkerID: {Launcher: "tmux", ID: "@2", Name: "w1"},
	}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	swap(t, &launch.CallDeadline, 50*time.Millisecond)
	calls = new([]string)
	tm := launch.Tmux{Bin: "tmux", Run: func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "-u" {
			args = args[1:]
		}
		*calls = append(*calls, args[0])
		if answer, ok := answers[args[0]]; ok {
			return []byte(answer()), nil
		}
		<-ctx.Done()
		return nil, errors.New("signal: killed")
	}}
	swap(t, &upPick, func(string) (launch.Launcher, error) { return tm, nil })
	swap(t, &upTmuxCtl, tm)
	return m, calls
}

// A tmux that does not answer stops qm up and qm down where they are: nothing
// else is asked of it and no record changes.
func TestASilentTmuxStopsTheCommand(t *testing.T) {
	for command, args := range map[string][]string{
		"qm up":   {"up", "--yes"},
		"qm down": {"down", "--yes"},
	} {
		t.Run(command, func(t *testing.T) {
			_, calls := silentTmux(t, nil)
			before := stateFiles(t)
			saidStopped(t, stoppedRun(t, args...), command, tmuxNoAnswer)
			if !slices.Equal(*calls, []string{"list-windows"}) {
				t.Errorf("tmux calls %q, want the silent one alone", *calls)
			}
			if after := stateFiles(t); !maps.Equal(before, after) {
				t.Errorf("state before:\n%v\nafter:\n%v", before, after)
			}
		})
	}
}

// The window qm down was closing is gone all the same: the command stops there,
// and writes nothing after it. What qm down saved before the close stays, as
// after an interrupt.
func TestASilentKillStopsDown(t *testing.T) {
	windows := map[string]string{"@1": "proj-coord", "@2": "w1"}
	var calls *[]string
	listed := func() string {
		var b strings.Builder
		for _, id := range slices.Sorted(maps.Keys(windows)) {
			// one dead pane: an idle window
			b.WriteString(strings.Join([]string{id, "$1", "1", "1", "0", "100", "/dev/ttys001", "zsh", windows[id]}, "|qm|"))
			b.WriteByte('\n')
		}
		return b.String()
	}
	m, calls := silentTmux(t, map[string]func() string{"list-windows": listed})
	tm := upTmuxCtl
	inner := tm.Run
	var atKill map[string]string
	tm.Run = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		if args[0] == "if-shell" {
			atKill = stateFiles(t)
			// args[len(args)-2] is "kill-window -t ID"
			delete(windows, strings.TrimPrefix(args[len(args)-2], "kill-window -t "))
		}
		return inner(ctx, bin, args...)
	}
	swap(t, &upPick, func(string) (launch.Launcher, error) { return tm, nil })
	swap(t, &upTmuxCtl, tm)
	saidStopped(t, stoppedRun(t, "down", "--yes"), "qm down", tmuxNoAnswer)
	if len(windows) != 1 {
		t.Errorf("windows %v, want one killed", windows)
	}
	if n := len(*calls); n == 0 || (*calls)[n-1] != "if-shell" || slices.Index(*calls, "if-shell") != n-1 {
		t.Errorf("tmux calls %q, want the silent kill to be the last", *calls)
	}
	if after := stateFiles(t); !maps.Equal(atKill, after) {
		t.Errorf("state at the silent kill:\n%v\nafter:\n%v", atKill, after)
	}
	p := loadProject(t, m.root)
	if p.Sessions[upCoordID].ID != "@1" || p.Sessions[upWorkerID].ID != "@2" {
		t.Errorf("sessions %+v, want both windows recorded", p.Sessions)
	}
}

// qm spawn worker whose new window tmux does not confirm stops there. The
// worker's reservation, brief and script stay, as after an interrupt, for the
// next qm up to read; no record of the project changes.
func TestSpawnWorkerStopsAtASilentTmux(t *testing.T) {
	routeHermetic(t)
	// Long enough for a new script to start and write before it is ended.
	swap(t, &launch.CallDeadline, 2*time.Second)
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	windows := filepath.Join(dir, "windows")
	script := "#!/bin/sh\necho \"$1\" >> '" + log + "'\nif [ \"$1\" = new-window ]; then echo w >> '" + windows + "'; fi\nexec sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("AGTERM_SESSION_ID", "")
	t.Setenv("AGTERM_SOCKET", "")
	t.Setenv("CLAUDE_PID", "")
	t.Setenv("QM_PROJECT_ID", "")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
	swap(t, &sessionOfCaller, func() string { return "" })
	repo := routeRepo(t)
	claude := os.Getenv("CLAUDE_CONFIG_DIR")
	(&upMachine{root: repo}).fixture(t, "claude.json", filepath.Join(claude, ".claude.json"))
	brief := routeFile(t, t.TempDir(), "brief.md", "Fix the typo in the readme.\n")
	before := stateFiles(t)

	stderr := stoppedRun(t, "spawn", "worker", "--brief", brief, "--type", "docs", "--size", "S", "--hint", "sonnet/low", "--name", "w1", "--cwd", repo)

	saidStopped(t, stderr, "qm spawn", "tmux did not answer in 2 s")
	if b, err := os.ReadFile(windows); string(b) != "w\n" {
		t.Errorf("windows opened %q (%v), want one", b, err)
	}
	if b, err := os.ReadFile(log); string(b) != "new-window\n" {
		t.Errorf("tmux calls %q (%v), want the silent one alone", b, err)
	}
	after := stateFiles(t)
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s changed", path)
		}
		delete(after, path)
	}
	var reserved int
	for path := range after {
		switch {
		case strings.HasPrefix(path, "spawning/"):
			reserved++
		case strings.HasPrefix(path, "launch/"): // the brief and the script
		default:
			t.Errorf("a new record: %s", path)
		}
	}
	if reserved != 1 {
		t.Errorf("new files %v, want one reservation", slices.Sorted(maps.Keys(after)))
	}
}
