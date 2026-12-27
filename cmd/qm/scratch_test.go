package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/hooks"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// handedOffID is an earlier worker's session, of w1's name.
const handedOffID = "11111111-2222-4333-8444-555555555555"

// scratchpads gives worker w1 a scratchpad that its own hook recorded, and
// an earlier worker of the name one too, and returns the two folders: w1's,
// which qm marks done, and the earlier one's.
func scratchpads(t *testing.T, m *finishMachine) (own, earlier string) {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_TMPDIR", tmp)
	p := loadProject(t, m.root)
	if err := declog.Append(route.Record{
		Time: time.Now().UTC().Add(-2 * time.Hour), Kind: "worker", Name: "w1", Cwd: m.wt, Branch: "feature-x", Project: m.root,
		UpProject: p.ID, ClaudeSession: handedOffID,
		Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
	}); err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for i, sid := range []string{upWorkerID, handedOffID} {
		dir := filepath.Join(tmp, "claude-"+strconv.Itoa(os.Getuid()), "s", strconv.Itoa(i), "scratchpad")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "clone"), make([]byte, 1000), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QM_ROLE", "worker")
		hooks.Serve("read-budget", strings.NewReader(fmt.Sprintf(`{"session_id":%q,"tool_name":"Write","scratchpad_dir":%q}`, sid, dir)), io.Discard, config.Defaults())
		t.Setenv("QM_ROLE", "")
		dirs = append(dirs, dir)
	}
	return dirs[0], dirs[1]
}

func padKept(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if !padFull(d) {
			t.Errorf("%s was emptied", d)
		}
	}
}

// padFull says dir still holds its file, padEmptied that it is still a folder
// and holds nothing.
func padFull(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "clone"))
	return err == nil
}

func padEmptied(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) == 0
}

// onlyOwnGone says the marked worker's scratchpad went, with both its lines,
// and the earlier worker's stayed and was not spoken of.
func onlyOwnGone(t *testing.T, out, own, earlier string) {
	t.Helper()
	for _, line := range []string{"worker w1: emptying its scratchpad " + own + ", about ", "worker w1: emptied its scratchpad " + own + ", about "} {
		if !strings.Contains(out, line) {
			t.Errorf("out = %q, want the line %q", out, line)
		}
	}
	if !padEmptied(own) || strings.Contains(out, earlier) {
		t.Errorf("emptied: %v; out = %q", padEmptied(own), out)
	}
	padKept(t, earlier)
}

func TestFinishEmptiesTheMarkedScratchpad(t *testing.T) {
	m := newFinishMachine(t)
	own, earlier := scratchpads(t, m)
	code, out, errs := runQM("finish", "w1")
	if code != 0 {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	onlyOwnGone(t, out, own, earlier)
}

func TestFinishDryRunKeepsTheScratchpads(t *testing.T) {
	m := newFinishMachine(t)
	own, earlier := scratchpads(t, m)
	code, out, errs := runQM("finish", "--dry-run", "w1")
	if code != 0 || !strings.Contains(out, "worker w1: its scratchpad "+own+", about ") || !strings.Contains(out, " would be emptied if its tab is closed or gone and it does not run") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	padKept(t, own, earlier)
}

// A removal that fails is said and is no failed finish.
func TestFinishSaysAScratchpadItCouldNotRemove(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root removes everything")
	}
	m := newFinishMachine(t)
	own, _ := scratchpads(t, m)
	// Made read-only at every look, also the one after the repair.
	swap(t, &finishLive, func() (map[string]bool, error) {
		return map[string]bool{}, os.Chmod(own, 0o500)
	})
	t.Cleanup(func() { _ = os.Chmod(own, 0o700) })
	code, out, errs := runQM("finish", "w1")
	if code != 0 || !strings.Contains(out, "worker w1: its scratchpad "+own+" is left: not all of it was removed: ") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
}

func TestUpDoneEmptiesTheMarkedScratchpad(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, m *finishMachine){
		"its tab is closed": func(t *testing.T, m *finishMachine) { rowsOf(t, watch.Stopped, m.wt) },
		"its tab is gone": func(t *testing.T, m *finishMachine) {
			rowsOf(t, watch.Gone, m.wt)
			clear(m.term.open)
		},
		// The record a handoff leaves names the session before; its folder
		// is not the marked one's.
		"a worker that handed off": func(t *testing.T, m *finishMachine) {
			rowsOf(t, watch.Stopped, m.wt)
			p := loadProject(t, m.root)
			if err := declog.Append(route.Record{
				Time: time.Now().UTC().Add(-time.Hour), Kind: "worker", Name: "w1", Cwd: m.wt, Branch: "feature-x", Project: m.root,
				UpProject: p.ID, ClaudeSession: upWorkerID, Replaces: handedOffID,
				Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
			}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newFinishMachine(t)
			own, earlier := scratchpads(t, m)
			setup(t, m)
			code, out, errs := runQM("up", "done", "w1")
			if code != 0 {
				t.Errorf("exit %d, out %q, err %q", code, out, errs)
			}
			onlyOwnGone(t, out, own, earlier)
		})
	}
}

func TestUpDoneKeepsTheScratchpad(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, m *finishMachine, own string)
		args  []string
		want  string // after "worker w1: its scratchpad <own> is left: "
	}{
		"--keep-open":       {func(*testing.T, *finishMachine, string) {}, []string{"--keep-open"}, "--keep-open keeps it"},
		"a working worker":  {func(t *testing.T, m *finishMachine, _ string) { rowsOf(t, watch.Working, m.wt) }, nil, "its tab was left open"},
		"a waiting worker":  {func(t *testing.T, m *finishMachine, _ string) { rowsOf(t, watch.Waiting, m.wt) }, nil, "its tab was left open"},
		"a state not known": {func(t *testing.T, m *finishMachine, _ string) { rowsOf(t, watch.Unknown, m.wt) }, nil, "its tab was left open"},
		"a gone worker's tab that runs something": {func(t *testing.T, m *finishMachine, _ string) {
			rowsOf(t, watch.Gone, m.wt)
			m.term.idle = nil
		}, nil, "its tab was left open"},
		"a closed tab, and the worker still runs": {func(t *testing.T, m *finishMachine, _ string) {
			rowsOf(t, watch.Stopped, m.wt)
			// Seen running only once its tab is closed: it has not ended.
			calls := 0
			swap(t, &finishLive, func() (map[string]bool, error) {
				calls++
				return map[string]bool{upWorkerID: calls > 1}, nil
			})
		}, nil, "the worker still runs"},
		// After /clear the session files name a new id; the arguments of
		// the worker's claude keep the old one.
		"a worker after /clear": {func(t *testing.T, m *finishMachine, _ string) {
			rowsOf(t, watch.Stopped, m.wt)
			liveWorker(t)
		}, nil, "the worker still runs"},
		// It may be the file that turns the removal off.
		"a config that does not parse": {func(t *testing.T, m *finishMachine, _ string) {
			rowsOf(t, watch.Stopped, m.wt)
			writeConfig(t, `{"worker":`)
		}, nil, "the config does not read: "},
	} {
		t.Run(name, func(t *testing.T) {
			m := newFinishMachine(t)
			own, earlier := scratchpads(t, m)
			tc.setup(t, m, own)
			code, out, errs := runQM(append([]string{"up", "done", "w1"}, tc.args...)...)
			if code != 0 || !strings.Contains(out, "marked w1 done") {
				t.Errorf("exit %d, out %q, err %q", code, out, errs)
			}
			if want := "worker w1: its scratchpad " + own + " is left: " + tc.want; !strings.Contains(out, want) {
				t.Errorf("out = %q, want %q", out, want)
			}
			padKept(t, own, earlier)
		})
	}
}

func TestUpDoneWithTheCleanupOffSaysNothing(t *testing.T) {
	m := newFinishMachine(t)
	own, earlier := scratchpads(t, m)
	rowsOf(t, watch.Stopped, m.wt)
	writeConfig(t, `{"worker":{"scratch_cleanup":false}}`)
	code, out, errs := runQM("up", "done", "w1")
	if code != 0 || strings.Contains(out, "scratchpad") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	padKept(t, own, earlier)
}

// A record that cannot be read is said, never taken for none.
func TestUpDoneSaysARecordItCouldNotRead(t *testing.T) {
	m := newFinishMachine(t)
	own, _ := scratchpads(t, m)
	rowsOf(t, watch.Stopped, m.wt)
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster", "sessions")
	record := filepath.Join(state, upWorkerID+".scratch")
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(state, handedOffID+".scratch"), record); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runQM("up", "done", "w1")
	if code != 0 || !strings.Contains(out, "worker w1: its scratchpad is left: the record of session "+upWorkerID+" could not be read: ") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	padKept(t, own)
}

// A worker kept because it ran loses its scratchpad to a later qm up done.
func TestUpDoneAgainEmptiesTheScratchpad(t *testing.T) {
	m := newFinishMachine(t)
	own, earlier := scratchpads(t, m)
	rowsOf(t, watch.Working, m.wt)
	if code, out, errs := runQM("up", "done", "w1"); code != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errs)
	}
	padKept(t, own, earlier)
	rowsOf(t, watch.Stopped, m.wt)
	code, out, errs := runQM("up", "done", "w1")
	if code != 0 {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
	onlyOwnGone(t, out, own, earlier)
}

// unconfirmedID is a later launch of w1's name that nothing confirmed.
const unconfirmedID = "77777777-6666-4555-8444-333333333333"

// unconfirmedAttempt logs such a launch, and records a scratchpad for it.
func unconfirmedAttempt(t *testing.T, m *finishMachine, own string) string {
	t.Helper()
	p := loadProject(t, m.root)
	if err := declog.Append(route.Record{
		Time: time.Now().UTC().Add(-time.Minute), Kind: "worker", Name: "w1", Cwd: m.wt, Branch: "feature-x", Project: m.root,
		UpProject: p.ID, ClaudeSession: unconfirmedID, Detail: spawn.DetailNotConfirmed + "script",
		Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
	}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(filepath.Dir(filepath.Dir(own)), "9", "scratchpad")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "clone"), make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QM_ROLE", "worker")
	hooks.Serve("read-budget", strings.NewReader(fmt.Sprintf(`{"session_id":%q,"tool_name":"Write","scratchpad_dir":%q}`, unconfirmedID, dir)), io.Discard, config.Defaults())
	t.Setenv("QM_ROLE", "")
	return dir
}

// A dry run speaks of the folders of every session the real run would mark.
func TestFinishDryRunNamesEverySessionItWouldMark(t *testing.T) {
	m := newFinishMachine(t)
	own, earlier := scratchpads(t, m)
	attempt := unconfirmedAttempt(t, m, own)
	code, out, errs := runQM("finish", "--dry-run", "w1")
	for _, dir := range []string{own, attempt} {
		if want := "worker w1: its scratchpad " + dir + ", "; !strings.Contains(out, want) {
			t.Errorf("exit %d, out %q, err %q, want %q", code, out, errs, want)
		}
	}
	if strings.Contains(out, "may mark more") {
		t.Errorf("out = %q: every running session was read", out)
	}
	padKept(t, own, earlier, attempt)
	code, out, errs = runQM("finish", "w1")
	for _, dir := range []string{own, attempt} {
		if want := "worker w1: emptied its scratchpad " + dir + ", "; !strings.Contains(out, want) || !padEmptied(dir) {
			t.Errorf("exit %d, out %q, err %q, want %q", code, out, errs, want)
		}
	}
	padKept(t, earlier)
}

// With the running sessions not all read, the real run may find more to
// mark than the dry run can know.
func TestFinishDryRunSaysItMayMarkMore(t *testing.T) {
	m := newFinishMachine(t)
	own, _ := scratchpads(t, m)
	attempt := unconfirmedAttempt(t, m, own)
	dir, err := paths.ClaudeDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions", "unread.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runQM("finish", "--dry-run", "w1")
	if !strings.Contains(out, "may mark more sessions of the name done") || strings.Contains(out, attempt) {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
}

// qm up done and qm finish keep a scratchpad that holds a repository, or that
// a session they do not mark has recorded too: here the earlier worker's.
func TestUpDoneAndFinishKeepAHeldOrSharedScratchpad(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, own string)
		why   string
	}{
		"a repository in it": {func(t *testing.T, own string) {
			if err := os.MkdirAll(filepath.Join(own, "wt", ".git"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "it holds a git repository or worktree: wt/.git"},
		"another session's record": {func(t *testing.T, own string) {
			record := filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster", "sessions", handedOffID+".scratch")
			if err := os.WriteFile(record, []byte(own), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "another session has it recorded too"},
	} {
		for _, args := range [][]string{{"up", "done", "w1"}, {"finish", "--dry-run", "w1"}, {"finish", "w1"}} {
			t.Run(name+"/"+strings.Join(args, " "), func(t *testing.T) {
				m := newFinishMachine(t)
				own, earlier := scratchpads(t, m)
				rowsOf(t, watch.Stopped, m.wt)
				tc.setup(t, own)
				code, out, errs := runQM(args...)
				verb := " is left: "
				if args[1] == "--dry-run" && strings.HasPrefix(tc.why, "it holds") {
					verb = " is kept while "
				}
				if want := "worker w1: its scratchpad " + own + verb + tc.why + "\n"; code != 0 || !strings.Contains(out, want) {
					t.Errorf("exit %d, out %q, err %q, want %q", code, out, errs, want)
				}
				padKept(t, own, earlier)
			})
		}
	}
}
