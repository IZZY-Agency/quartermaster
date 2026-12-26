package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// fakeRow is an agterm with one tab, tab-1, and its info line.
type fakeRow struct {
	mu     sync.Mutex
	info   string
	plain  bool       // the line is not markdown
	hides  int        // the line expires after that many seconds
	calls  [][]string // the arguments of every call
	starts int        // update processes the hook started
	// atStart is the sessions' saved state as each of them found it.
	atStart []string
	gone    bool // tab-1 is not listed
	down    bool // every call fails
	deny    bool // session info fails
}

func (f *fakeRow) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(args))
	if f.down {
		return nil, errors.New("agterm is not running")
	}
	var result any
	switch {
	case args[0] == "tree":
		tab := map[string]any{"id": "tab-1", "name": "w"}
		if f.info != "" {
			tab["info"], tab["infoMarkdown"], tab["infoHideAfter"] = f.info, !f.plain, f.hides
		}
		sessions := []any{tab}
		if f.gone {
			sessions = []any{}
		}
		result = map[string]any{"tree": map[string]any{"workspaces": []any{map[string]any{"id": "ws", "sessions": sessions}}}}
	case args[0] == "session" && args[1] == "info":
		if f.deny {
			return nil, errors.New("refused")
		}
		// session info --markdown TEXT --target ID --json
		if args[2] != "--markdown" || args[4] != "--target" || args[5] != "tab-1" {
			return nil, fmt.Errorf("unexpected arguments %v", args)
		}
		f.info, f.plain, f.hides = args[3], false, 0
	default:
		return nil, errors.New("no window list") // the frontmost tree is read
	}
	return json.Marshal(map[string]any{"ok": true, "result": result})
}

// sets counts the calls that change the line.
func (f *fakeRow) sets() int {
	n := 0
	for _, c := range f.calls {
		if len(c) > 1 && c[0] == "session" && c[1] == "info" {
			n++
		}
	}
	return n
}

// unlockedStates reads every session's state under its lock, which must be
// free: an update is never started while the hook holds one.
func unlockedStates(t *testing.T) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster", "sessions", "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("session states %v, %v", paths, err)
	}
	var all strings.Builder
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Errorf("an update was started under the lock of %s: %v", path, err)
		}
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
		_ = f.Close()
	}
	return all.String()
}

// The update is started once the hook has decided about the handoff and saved
// that, outside the state's lock.
func TestRowLineStartsAfterTheStateIsSaved(t *testing.T) {
	_, f, post := rowSetup(t)
	want(t, post(90), "note")
	if len(f.atStart) != 1 || !strings.Contains(f.atStart[0], `"last_note_ctx":90000`) {
		t.Errorf("state at the start: %v, want the note saved", f.atStart)
	}
}

// rowSetup is a worker on opus/high in tab-1 with a 100,000-token window, so
// 1,000 tokens are a percent. post runs its context-limit hook at pct percent.
// The update process the hook starts runs here, before the hook returns.
func rowSetup(t *testing.T) (config.Config, *fakeRow, func(pct int) []byte) {
	t.Helper()
	cfg := setup(t)
	t.Setenv("QM_AUTOCOMPACT", "100000")
	t.Setenv("QM_TIER", "opus/high")
	t.Setenv("AGTERM_SESSION_ID", "tab-1")
	f := &fakeRow{}
	old := rowAgterm
	rowAgterm = launch.Agterm{Bin: "agtermctl", Run: f.run}
	start := startDetached
	startDetached = func(argv []string) (*os.Process, error) {
		if len(argv) != 3 || argv[1] != RowLineCommand {
			t.Errorf("started %q, want qm %s TEXT", argv, RowLineCommand)
			return nil, errors.New("unexpected")
		}
		f.starts++
		f.atStart = append(f.atStart, unlockedStates(t))
		UpdateRowLine(argv[2])
		return nil, nil
	}
	t.Cleanup(func() { rowAgterm, startDetached = old, start })
	post := func(pct int) []byte {
		return fireEvent(t, cfg, "context-limit", "PostToolUse", "Bash", bash("ls"), usageTranscript(t, 0, 0, pct*1000))
	}
	return cfg, f, post
}

const (
	dim    = `^[opus/high · %d%%](dim: true)`
	orange = `^[opus/high · %d%%](color: "orange")`
	red    = `^[opus/high · %d%%](color: "red")`
)

// The line is written when its text changes: in steps of 5 points, and at
// once when its colour does. Between those nothing calls agterm at all.
func TestRowLineStepsAndColours(t *testing.T) {
	_, f, post := rowSetup(t)
	for _, s := range []struct {
		pct   int
		line  string
		shown int
		sets  int
	}{
		{10, dim, 10, 1},
		{14, dim, 10, 1},
		{15, dim, 15, 2},
		{62, dim, 62, 3},
		{66, dim, 62, 3},
		{69, dim, 69, 4},
		{70, orange, 70, 5}, // 15 points under the handoff percent, 85
		{74, orange, 70, 5},
		{84, orange, 84, 6},
		{85, red, 85, 7},
		{20, dim, 20, 8}, // after a compaction
	} {
		before := len(f.calls)
		post(s.pct)
		if got, want := f.info, fmt.Sprintf(s.line, s.shown); got != want {
			t.Errorf("at %d%%: line %q, want %q", s.pct, got, want)
		}
		if f.sets() != s.sets {
			t.Errorf("at %d%%: %d writes, want %d", s.pct, f.sets(), s.sets)
		}
		if s.shown != s.pct && len(f.calls) != before {
			t.Errorf("at %d%%: agterm was called with nothing to change: %v", s.pct, f.calls[before:])
		}
	}
}

// The colours follow worker.handoff_percent.
func TestRowLineColoursFollowTheHandoffPercent(t *testing.T) {
	cfg, f, _ := rowSetup(t)
	sixty := 60
	cfg.Worker.HandoffPercent = &sixty
	for _, s := range []struct {
		pct  int
		line string
	}{{44, dim}, {45, orange}, {59, orange}, {60, red}} {
		fireEvent(t, cfg, "context-limit", "PostToolUse", "Bash", bash("ls"), usageTranscript(t, 0, 0, s.pct*1000))
		if got, want := f.info, fmt.Sprintf(s.line, s.pct); got != want {
			t.Errorf("at %d%%: line %q, want %q", s.pct, got, want)
		}
	}
}

// A line someone else set is left alone, and agterm is not asked again until
// the text would change; once the row has none, it is written again.
func TestRowLineLeavesAForeignLine(t *testing.T) {
	_, f, post := rowSetup(t)
	f.info = "deploying"
	post(10)
	if f.info != "deploying" || f.sets() != 0 {
		t.Fatalf("a foreign line was replaced: %q, calls %v", f.info, f.calls)
	}
	n := len(f.calls)
	post(11)
	if len(f.calls) != n {
		t.Errorf("agterm was called again with nothing to change: %v", f.calls[n:])
	}
	f.info = ""
	post(20)
	if want := fmt.Sprintf(dim, 20); f.info != want {
		t.Errorf("line %q, want %q", f.info, want)
	}
	f.info = "mine"
	post(30)
	if f.info != "mine" {
		t.Errorf("a line set over qm's was replaced: %q", f.info)
	}
}

// A line qm has no record of is someone else's, also when it reads as qm's
// would: it stays when the share changes.
func TestRowLineDoesNotAdoptAMatchingLine(t *testing.T) {
	_, f, post := rowSetup(t)
	f.info = fmt.Sprintf(dim, 10)
	post(10)
	post(20)
	if want := fmt.Sprintf(dim, 10); f.info != want || f.sets() != 0 {
		t.Errorf("line %q, %d writes, want %q left alone", f.info, f.sets(), want)
	}
}

// A successor in the same tab, a new Claude session, takes over the line qm
// wrote there.
func TestRowLineIsRememberedPerTab(t *testing.T) {
	cfg, f, post := rowSetup(t)
	post(60)
	b, err := json.Marshal(map[string]any{
		"session_id": "successor", "transcript_path": usageTranscript(t, 0, 0, 5000),
		"cwd": t.TempDir(), "hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": bash("ls"),
	})
	if err != nil {
		t.Fatal(err)
	}
	Handle("context-limit", strings.NewReader(string(b)), cfg)
	if want := fmt.Sprintf(dim, 5); f.info != want {
		t.Errorf("line %q, want %q", f.info, want)
	}
}

// A write that failed is tried again when the text next changes, and the
// line it left on the row is still qm's.
func TestRowLineTriesAFailedWriteAtTheNextChange(t *testing.T) {
	_, f, post := rowSetup(t)
	post(80)
	f.deny = true
	post(85)
	f.deny = false
	starts := f.starts
	post(86)
	if f.starts != starts {
		t.Errorf("an update was started with nothing to change")
	}
	post(90)
	if want := fmt.Sprintf(red, 90); f.info != want {
		t.Errorf("line %q, want %q", f.info, want)
	}
}

// A line qm has since replaced is not qm's any more: put back by someone
// else, it stays. So does a line in another form than qm writes.
func TestRowLineOwnsOnlyWhatItLastWrote(t *testing.T) {
	for name, set := range map[string]func(f *fakeRow){
		"a replaced line": func(f *fakeRow) { f.info = fmt.Sprintf(dim, 60) },
		"plain text":      func(f *fakeRow) { f.plain = true },
		"with an expiry":  func(f *fakeRow) { f.hides = 30 },
	} {
		t.Run(name, func(t *testing.T) {
			_, f, post := rowSetup(t)
			post(60)
			post(65)
			set(f)
			was := f.info
			post(75)
			if f.info != was {
				t.Errorf("line %q, want %q left alone", f.info, was)
			}
		})
	}
}

// agterm does not keep info lines across a relaunch: after a while the row
// is read again although the text would not change.
func TestRowLineIsReadAgainAfterAWhile(t *testing.T) {
	_, f, post := rowSetup(t)
	post(60)
	f.info = ""
	post(61)
	if f.info != "" {
		t.Fatalf("line %q written at once", f.info)
	}
	old := rowLineRecheck
	rowLineRecheck = 0
	t.Cleanup(func() { rowLineRecheck = old })
	post(61)
	if want := fmt.Sprintf(dim, 61); f.info != want {
		t.Errorf("line %q, want %q", f.info, want)
	}
}

// The calls go to the agterm the worker runs in, when AGTERM_SOCKET is an
// absolute path; anything else is not passed on.
func TestRowLineUsesTheWorkersSocket(t *testing.T) {
	for env, want := range map[string][]string{
		"/run/a b/agterm.sock": {"--socket", "/run/a b/agterm.sock"},
		"agterm.sock":          nil,
		"--help":               nil,
		"":                     nil,
	} {
		t.Run(env, func(t *testing.T) {
			_, f, post := rowSetup(t)
			t.Setenv("AGTERM_SOCKET", env)
			post(10)
			if f.sets() != 1 {
				t.Fatalf("calls %q, want one write", f.calls)
			}
			for _, c := range f.calls {
				i := slices.Index(c, "--socket")
				switch {
				case want == nil && (i >= 0 || env != "" && slices.Contains(c, env)):
					t.Errorf("call %q, want no socket", c)
				case want != nil && (i < 0 || !slices.Equal(c[i:], want)):
					t.Errorf("call %q, want it to end %q", c, want)
				}
			}
		})
	}
}

// QM_TIER is shown only when it is a model and effort qm writes; anything
// else shows the share alone.
func TestRowLineShowsOnlyAKnownTier(t *testing.T) {
	for tier, label := range map[string]string{
		"sonnet/medium":          "sonnet/medium · ",
		"haiku/low":              "haiku/low · ",
		"fable/max":              "fable/max · ",
		"":                       "",
		"opus":                   "",
		"gpt/high":               "",
		"opus/huge":              "",
		"opus/high](x) **big**":  "",
		"opus/high\nsecond line": "",
	} {
		t.Run(tier, func(t *testing.T) {
			_, f, post := rowSetup(t)
			t.Setenv("QM_TIER", tier)
			post(10)
			if want := "^[" + label + "10%](dim: true)"; f.info != want {
				t.Errorf("line %q, want %q", f.info, want)
			}
		})
	}
}

// The handoff note and the line count by QM_AUTOCOMPACT, whatever
// CLAUDE_CODE_AUTO_COMPACT_WINDOW says.
func TestContextLimitCountsByTheWindowQMSet(t *testing.T) {
	for _, env := range []string{"5000", "900M", "0", "soon"} {
		t.Run(env, func(t *testing.T) {
			cfg, f, _ := rowSetup(t)
			t.Setenv("QM_AUTOCOMPACT", "400000")
			t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", env)
			post := func(used int) []byte {
				return fireEvent(t, cfg, "context-limit", "PostToolUse", "Bash", bash("ls"), usageTranscript(t, 0, 0, used))
			}
			want(t, post(339999), "pass")
			want(t, post(340000), "note")
			if line := fmt.Sprintf(red, 85); f.info != line {
				t.Errorf("line %q, want %q", f.info, line)
			}
		})
	}
}

func TestRowLineNotWritten(t *testing.T) {
	for name, set := range map[string]func(*testing.T, *config.Config){
		"not under agterm": func(t *testing.T, _ *config.Config) { t.Setenv("AGTERM_SESSION_ID", "") },
		"under tmux":       func(t *testing.T, _ *config.Config) { t.Setenv("TMUX", "/tmp/tmux-1/default,1,0") },
		"no window":        func(t *testing.T, _ *config.Config) { t.Setenv("QM_AUTOCOMPACT", "") },
		"switched off": func(_ *testing.T, c *config.Config) {
			off := false
			c.Worker.InfoLine = &off
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, f, _ := rowSetup(t)
			set(t, &cfg)
			fireEvent(t, cfg, "context-limit", "PostToolUse", "Bash", bash("ls"), usageTranscript(t, 0, 0, 50000))
			if f.starts != 0 {
				t.Errorf("%d updates started, calls %q", f.starts, f.calls)
			}
		})
	}
}

// Whatever agterm does, the hook gives its note and logs no error.
func TestRowLineNeverFailsTheHook(t *testing.T) {
	for name, set := range map[string]func(*fakeRow){
		"down":     func(f *fakeRow) { f.down = true },
		"tab gone": func(f *fakeRow) { f.gone = true },
		"refused":  func(f *fakeRow) { f.deny = true },
	} {
		t.Run(name, func(t *testing.T) {
			_, f, post := rowSetup(t)
			set(f)
			want(t, post(90), "note")
			if f.info != "" {
				t.Errorf("line %q, want none", f.info)
			}
			if errs := records(t, "error"); slices.ContainsFunc(errs, func(r route.Record) bool { return r.Rule == "context-limit" }) {
				t.Errorf("errors logged: %+v", errs)
			}
		})
	}
}

// The note does not depend on the update process: one that cannot start, or
// never ends, neither delays nor drops it. That process is in a group of its
// own and holds neither of the hook's output streams.
func TestRowLineProcessDoesNotHoldTheHook(t *testing.T) {
	for name, hangs := range map[string]bool{"cannot start": false, "never ends": true} {
		t.Run(name, func(t *testing.T) {
			cfg := setup(t)
			t.Setenv("QM_AUTOCOMPACT", "100000")
			t.Setenv("AGTERM_SESSION_ID", "tab-1")
			dir := t.TempDir()
			pidFile, script := filepath.Join(dir, "pid"), filepath.Join(dir, "qm")
			if hangs {
				body := "#!/bin/sh\necho leaked\necho leaked >&2\necho $$ $(ps -o pgid= -p $$) > " + pidFile + ".tmp\nmv " + pidFile + ".tmp " + pidFile + "\nexec sleep 60\n"
				if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			argv := rowArgv
			rowArgv = func(text string) ([]string, error) { return []string{script, RowLineCommand, text}, nil }
			t.Cleanup(func() { rowArgv = argv })
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()
			stdout, stderr := os.Stdout, os.Stderr
			os.Stdout, os.Stderr = w, w
			start := time.Now()
			out := fireEvent(t, cfg, "context-limit", "PostToolUse", "Bash", bash("ls"), usageTranscript(t, 0, 0, 90000))
			took := time.Since(start)
			os.Stdout, os.Stderr = stdout, stderr
			want(t, out, "note")
			if took > 5*time.Second {
				t.Errorf("the hook took %v", took)
			}
			if !hangs {
				_ = w.Close()
				return
			}
			var pid, group int
			for end := time.Now().Add(10 * time.Second); pid == 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				if b, err := os.ReadFile(pidFile); err == nil {
					_, _ = fmt.Sscan(string(b), &pid, &group)
				}
			}
			if pid == 0 {
				t.Fatal("the update process did not start")
			}
			t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
			if group != pid {
				t.Errorf("process %d is in group %d, want its own", pid, group)
			}
			_ = w.Close()
			_ = r.SetReadDeadline(time.Now().Add(2 * time.Second))
			if b, err := io.ReadAll(r); err != nil || len(b) != 0 {
				t.Errorf("the hook's streams: %q, %v, want the process to hold neither", b, err)
			}
		})
	}
}

// The update process has one deadline for all of its work, and at it ends its
// process group, so agtermctl and what that started end with it.
func TestUpdateRowLineEndsItsGroupAtTheDeadline(t *testing.T) {
	setup(t)
	t.Setenv("AGTERM_SESSION_ID", "tab-1")
	dir := t.TempDir()
	pidFile, bin := filepath.Join(dir, "pids"), filepath.Join(dir, "agtermctl")
	body := "#!/bin/sh\ntrap '' TERM HUP INT\nsleep 60 &\necho $$ $! > " + pidFile + ".tmp\nmv " + pidFile + ".tmp " + pidFile + "\nwait\n"
	if err := os.WriteFile(bin, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(rowHelperEnv, bin)
	p, err := startDetached([]string{os.Args[0], "-test.run=^TestRowUpdateHelper$"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-p.Pid, syscall.SIGKILL) })
	ended := make(chan *os.ProcessState, 1)
	go func() {
		state, err := p.Wait()
		if err != nil {
			t.Error(err)
		}
		ended <- state
	}()
	select {
	case state := <-ended:
		if ws, ok := state.Sys().(syscall.WaitStatus); !ok || ws.Signal() != syscall.SIGKILL {
			t.Errorf("the update ended with %v, want its group killed", state)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the update did not end at its deadline")
	}
	var child, grandchild int
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Sscan(string(b), &child, &grandchild)
	for _, pid := range []int{child, grandchild} {
		for end := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("process %d of the update still runs", pid)
				break
			}
		}
	}
}

// rowHelperEnv names the agtermctl of TestRowUpdateHelper.
const rowHelperEnv = "QM_TEST_ROW_AGTERMCTL"

// TestRowUpdateHelper is the update process of the test above, and does
// nothing in a run of the tests.
func TestRowUpdateHelper(t *testing.T) {
	bin := os.Getenv(rowHelperEnv)
	if bin == "" {
		return
	}
	rowAgterm = launch.Agterm{Bin: bin, Run: launch.Exec}
	rowUpdateTime = 2 * time.Second
	UpdateRowLine("x")
}
