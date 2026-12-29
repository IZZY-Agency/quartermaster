package hooks

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
)

// A worker's hook records its session's scratchpad folder in a file of its
// own, the first time it sees one, so that qm can remove it with the worker.
func TestAWorkerRecordsTheScratchpadOnce(t *testing.T) {
	no := false
	off := config.Defaults()
	off.Worker.ScratchCleanup = &no
	for name, tc := range map[string]struct {
		role string
		cfg  config.Config
		want string
	}{
		"a worker":        {"worker", config.Defaults(), "/tmp/claude-1/s/1/scratchpad"},
		"the switch off":  {"worker", off, ""},
		"not a qm worker": {"", config.Defaults(), ""},
		"a coordinator":   {"coordinator", config.Defaults(), ""},
		"a reviewer":      {"reviewer", config.Defaults(), ""},
	} {
		t.Run(name, func(t *testing.T) {
			scratchWorker(t)
			t.Setenv("QM_ROLE", tc.role)
			call := func(field string) {
				in := `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"true"}` + field + `}`
				serve("read-budget", in, tc.cfg)
			}
			call("") // a session with no scratchpad
			call(`,"scratchpad_dir":"/tmp/claude-1/s/1/scratchpad"`)
			call(`,"scratchpad_dir":"/tmp/claude-1/s/2/scratchpad"`)
			if got := recorded(t, "s1"); got != tc.want {
				t.Errorf("recorded = %q, want %q", got, tc.want)
			}
		})
	}
}

// serve runs the hook as qm hook does, and returns what it printed.
func serve(name, in string, cfg config.Config) string {
	var out bytes.Buffer
	Serve(name, strings.NewReader(in), &out, cfg)
	return out.String()
}

const padInput = `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"true"},"scratchpad_dir":"/tmp/claude-1/s/1/scratchpad"}`

// scratchWorker makes the test a qm worker with an empty state folder, and
// returns the file that would hold session s1's scratchpad record.
func scratchWorker(t *testing.T) string {
	t.Helper()
	state := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("QM_ROLE", "worker")
	dir := filepath.Join(state, "quartermaster", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "s1.scratch")
}

func recorded(t *testing.T, sid string) string {
	t.Helper()
	got, err := RecordedScratch(sid)
	if err != nil {
		t.Fatalf("RecordedScratch: %v", err)
	}
	return got
}

// Every worker hook records it, whatever its rule does.
func TestAnyWorkerHookRecordsTheScratchpad(t *testing.T) {
	no := false
	off := config.Defaults()
	off.Rules = map[string]string{"force-push": "off"}
	quiet := config.Defaults()
	quiet.Worker.ScratchCleanup = &no
	for name, tc := range map[string]struct {
		hook string
		cfg  config.Config
		want string
	}{
		"a rule with no state": {"pattern-kill", config.Defaults(), "/tmp/claude-1/s/1/scratchpad"},
		"a rule switched off":  {"force-push", off, "/tmp/claude-1/s/1/scratchpad"},
		"a turn hook":          {"turn-start", config.Defaults(), "/tmp/claude-1/s/1/scratchpad"},
		"the cleanup off":      {"pattern-kill", quiet, ""},
	} {
		t.Run(name, func(t *testing.T) {
			scratchWorker(t)
			serve(tc.hook, padInput, tc.cfg)
			if got := recorded(t, "s1"); got != tc.want {
				t.Errorf("recorded = %q, want %q", got, tc.want)
			}
		})
	}
}

// The record is a file of its own: the rules' state is neither locked nor
// written for it.
func TestTheScratchpadRecordLeavesTheRulesStateAlone(t *testing.T) {
	path := filepath.Join(filepath.Dir(scratchWorker(t)), "s1.json")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	serve("pattern-kill", padInput, config.Defaults())
	if got := recorded(t, "s1"); got != "/tmp/claude-1/s/1/scratchpad" {
		t.Errorf("recorded = %q while the state was held", got)
	}
	if b, err := os.ReadFile(path); err != nil || len(b) != 0 {
		t.Errorf("the state is %q, %v, want it untouched", b, err)
	}
}

// The record is written whole under another name and renamed: only it is left.
func TestTheScratchpadRecordLeavesNoOtherFile(t *testing.T) {
	path := scratchWorker(t)
	serve("pattern-kill", padInput, config.Defaults())
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || entries[0].Name() != "s1.scratch" {
		t.Fatalf("the folder holds %v, %v", entries, err)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("record = %v, %v, want a file for this user only", info, err)
	}
}

// The record is published without replacing: of two hooks that both find
// none, the first to publish wins, and the other says nothing went wrong.
func TestTheFirstScratchpadRecordStays(t *testing.T) {
	path := scratchWorker(t)
	beforeScratchPublish = func() {
		beforeScratchPublish = func() {}
		if err := writeScratch("s1", "/tmp/first"); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { beforeScratchPublish = func() {} })
	if err := writeScratch("s1", "/tmp/second"); err != nil {
		t.Errorf("writeScratch = %v, want success: there is a record", err)
	}
	if got := recorded(t, "s1"); got != "/tmp/first" {
		t.Errorf("recorded = %q, want the first", got)
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
		t.Errorf("the folder holds %v, %v", entries, err)
	}
}

// The scratchpad is stored once the rule's answer is written, and a store that
// fails or blocks changes nothing of it and logs nothing.
func TestTheRuleAnswersBeforeTheScratchpadIsStored(t *testing.T) {
	const kill = `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"pkill -f claude"},"scratchpad_dir":"/tmp/claude-1/s/1/scratchpad"}`
	for name, end := range map[string]func(release <-chan struct{}) error{
		"fails":  func(<-chan struct{}) error { return errors.New("disk full") },
		"blocks": func(release <-chan struct{}) error { <-release; return nil },
		"panics": func(<-chan struct{}) error { panic("store") },
	} {
		t.Run(name, func(t *testing.T) {
			scratchWorker(t)
			// Closed in this subtest, before it waits for the store (settle).
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			plain := serve("pattern-kill", strings.Replace(kill, "scratchpad_dir", "other", 1), config.Defaults())
			if !strings.Contains(plain, "deny") {
				t.Fatalf("out = %q, want the pattern kill denied", plain)
			}
			before := errorRecords(t)
			var out bytes.Buffer
			stored := make(chan string, 1)
			old := storeScratch
			storeScratch = func(string, string) error {
				stored <- out.String()
				return end(release)
			}
			t.Cleanup(func() { storeScratch = old })
			start := time.Now()
			Serve("pattern-kill", strings.NewReader(kill), &out, config.Defaults())
			if took := time.Since(start); took > scratchWait+5*time.Second {
				t.Errorf("the hook took %v", took)
			}
			if out.String() != plain {
				t.Errorf("out = %q, want %q", out.String(), plain)
			}
			select {
			case seen := <-stored:
				if seen != plain {
					t.Errorf("stored while the answer was %q", seen)
				}
			default:
				t.Error("the store was not tried")
			}
			if n := errorRecords(t); n != before {
				t.Errorf("%d error records were logged", n-before)
			}
		})
	}
}

// errorRecords counts the decision log's records of kind error.
func errorRecords(t *testing.T) int {
	t.Helper()
	path, err := declog.Path()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(b), `"kind":"error"`)
}

// A scratchpad_dir of another shape is ignored and every rule still runs.
func TestAScratchpadThatIsNoStringStopsNoRule(t *testing.T) {
	for _, value := range []string{`42`, `{"path":"/tmp/x"}`, `["/tmp/x"]`, `true`, `null`} {
		t.Run(value, func(t *testing.T) {
			scratchWorker(t)
			in := `{"session_id":"s1","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"pkill -f claude"},"scratchpad_dir":` + value + `}`
			if out := Handle("pattern-kill", strings.NewReader(in), config.Defaults()); !strings.Contains(string(out), "deny") {
				t.Errorf("out = %q, want the pattern kill denied", out)
			}
			if got := recorded(t, "s1"); got != "" {
				t.Errorf("recorded = %q", got)
			}
		})
	}
}

// What cannot be read is an error, never "no scratchpad": a link is not
// followed, a FIFO not waited for, and no more than 4 KiB is read.
func TestRecordedScratchSaysWhatItCannotRead(t *testing.T) {
	const dir = "/tmp/claude-1/s/1/scratchpad"
	for name, make := range map[string]func(path string) error{
		"a link to another session's record": func(path string) error {
			other := filepath.Join(filepath.Dir(path), "s2.scratch")
			if err := os.WriteFile(other, []byte(dir), 0o600); err != nil {
				return err
			}
			return os.Symlink(other, path)
		},
		"a link to nothing": func(path string) error { return os.Symlink(path+".gone", path) },
		"a FIFO":            func(path string) error { return syscall.Mkfifo(path, 0o600) },
		"a folder":          func(path string) error { return os.Mkdir(path, 0o700) },
		"empty":             func(path string) error { return os.WriteFile(path, nil, 0o600) },
		"over 4 KiB": func(path string) error {
			return os.WriteFile(path, []byte("/"+strings.Repeat("a", 4096)), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := make(scratchWorker(t)); err != nil {
				t.Fatal(err)
			}
			if got, err := RecordedScratch("s1"); err == nil || got != "" {
				t.Errorf("RecordedScratch = %q, %v, want an error", got, err)
			}
		})
	}
	t.Run("no record", func(t *testing.T) {
		path := scratchWorker(t)
		if got := recorded(t, "s1"); got != "" {
			t.Errorf("recorded = %q", got)
		}
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("reading made the record: %v", err)
		}
	})
}

// An empty record and one too large each say what they are.
func TestRecordedScratchNamesAnEmptyAndAnOversizedRecord(t *testing.T) {
	for want, content := range map[string]string{
		"is empty":             "",
		"is larger than 4 KiB": "/" + strings.Repeat("a", 4096),
	} {
		path := scratchWorker(t)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := RecordedScratch("s1"); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("RecordedScratch: %v, want it %s", err, want)
		}
	}
}

// The seven-day sweep of the sessions' folder takes an old record too.
func TestTheSweepRemovesAnOldScratchpadRecord(t *testing.T) {
	old := filepath.Join(filepath.Dir(scratchWorker(t)), "gone.scratch")
	if err := os.WriteFile(old, []byte("/tmp/x"), 0o600); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-stateAge - time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	serve("read-budget", padInput, config.Defaults()) // a new session's state
	if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the old record is still there: %v", err)
	}
}

func TestScratchSessions(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if got, err := ScratchSessions(); err != nil || len(got) != 0 {
		t.Errorf("with no folder: %v, %v", got, err)
	}
	if err := writeScratch("s1", "/x/scratchpad"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state, "quartermaster", "sessions")
	for _, name := range []string{"s2.json", ".scratch", "s1.scratch-123"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := ScratchSessions(); err != nil || len(got) != 1 || got[0] != "s1" {
		t.Errorf("sessions %v, %v", got, err)
	}
}
