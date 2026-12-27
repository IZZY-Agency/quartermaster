package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// newCleanMachine is a newDiskMachine whose worker's Record names its tab.
func newCleanMachine(t *testing.T) *finishMachine {
	t.Helper()
	m := newDiskMachine(t)
	if err := declog.Append(route.Record{
		Time: time.Now().UTC().Add(-time.Hour), Kind: "worker", Name: "w1", Cwd: m.wt, Branch: "feature-x", Project: m.root,
		UpProject: up.ProjectID(m.root), ClaudeSession: upWorkerID, TermLauncher: "agterm", TermID: "t-w",
		Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
	}); err != nil {
		t.Fatal(err)
	}
	return m
}

// markDoneT is qm up done of w1, with args; the tab is closed unless they keep
// it.
func markDoneT(t *testing.T, m *finishMachine, args ...string) {
	t.Helper()
	rowsOf(t, watch.Stopped, m.wt)
	if code, out, errs := runQM(append([]string{"up", "done", "w1"}, args...)...); code != 0 {
		t.Fatalf("exit %d, out %q, err %q", code, out, errs)
	}
	if m.closedTab() == (len(args) > 0) {
		t.Fatalf("closed the tab: %v", m.closedTab())
	}
	if m.closedTab() {
		delete(m.term.open, "t-w") // the fake agterm still shows it
	}
}

// doneTabGone marks w1 done with --keep-open, and then its tab is gone: its
// scratchpad is as it was.
func doneTabGone(t *testing.T, m *finishMachine) {
	t.Helper()
	markDoneT(t, m, "--keep-open")
	delete(m.term.open, "t-w")
}

// padsLine is what the plan says of every scratchpad.
const padsLine = "scratchpads are listed by `qm disk`"

func hasLine(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("out lacks %q:\n%s", want, strings.ReplaceAll(out, os.TempDir(), "TMP"))
		}
	}
}

func (m *finishMachine) roots(t *testing.T) []string {
	return []string{m.root, m.wt, m.origin, stateDirT(t), os.Getenv("CLAUDE_CODE_TMPDIR")}
}

// qm clean --yes does for a worker marked done what qm finish does for it: the
// same lines, gh calls and terminal calls, and the same left on disk and in git.
func TestCleanIsFinishForADoneWorker(t *testing.T) {
	type left struct {
		wt, local, remote bool
		worktrees, refs   int
		term, gh          int
	}
	commit := regexp.MustCompile(`\b[0-9a-f]{12}\b`)
	after, said := map[string]left{}, map[string]string{}
	for _, args := range [][]string{{"finish", "w1"}, {"clean", "--yes"}} {
		m := newCleanMachine(t)
		own, earlier := scratchpads(t, m)
		doneTabGone(t, m)
		var asked []string
		run := finishRun
		swap(t, &finishRun, func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
			if bin == "gh" {
				asked = append(asked, strings.Join(args, " "))
			}
			return run(ctx, dir, bin, args...)
		})
		swap(t, &diskRun, up.DirRunner(func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
			if bin == "git" {
				return up.ExecRead(ctx, dir, bin, args...)
			}
			return run(ctx, dir, bin, args...)
		}))
		calls := len(m.term.acted())
		code, out, errs := runQM(args...)
		if code != 0 || errs != "" {
			t.Errorf("%v: exit %d, err %q, out\n%s", args, code, errs, out)
		}
		hasLine(t, out, "proof: pull request #7", "worktree "+m.wt+": removed", "branch feature-x: deleted", "remote branch o/r feature-x: deleted")
		after[args[0]] = left{isDirT(m.wt), m.branchThere(t), m.remoteThere(t),
			strings.Count(finishGitT(t, m.root, "worktree", "list"), "\n"), strings.Count(finishGitT(t, m.root, "for-each-ref"), "\n"),
			len(m.term.acted()) - calls, len(asked)}
		onlyOwnGone(t, out, own, earlier)
		said[args[0]] = commit.ReplaceAllString(strings.NewReplacer(m.wt, "WT", m.root, "ROOT", own, "PAD").Replace(out), "COMMIT")
	}
	if after["finish"] != after["clean"] || after["clean"].wt || after["clean"].local || after["clean"].remote {
		t.Errorf("left behind: %+v", after)
	}
	if !strings.Contains(said["clean"], "worker w1: `qm finish w1`\n"+said["finish"]+"removed in all: about ") {
		t.Errorf("finish says\n%s\nclean says\n%s", said["finish"], said["clean"])
	}
}

// A merged worker not marked done keeps everything.
func TestCleanLeavesAWorkerNotMarkedDone(t *testing.T) {
	m := newCleanMachine(t)
	own, earlier := scratchpads(t, m)
	before, calls := treeOf(t, m.roots(t)...), len(m.term.acted())
	for _, args := range [][]string{{"clean"}, {"clean", "--yes"}} {
		code, out, errs := runQM(args...)
		if code != 0 || errs != "" {
			t.Errorf("exit %d, err %q", code, errs)
		}
		hasLine(t, out, "left worktree "+m.wt+", ", "worker w1: not marked done; `qm finish w1`")
		if len(args) == 1 {
			hasLine(t, out, padsLine)
			for _, pad := range []string{own, earlier} {
				if strings.Contains(out, pad) {
					t.Errorf("the plan lists scratchpad %s:\n%s", pad, out)
				}
			}
		}
	}
	padKept(t, own, earlier)
	if m.done(t) || len(m.term.acted()) != calls || treeOf(t, m.roots(t)...) != before {
		t.Errorf("done %v, calls %v, or something changed", m.done(t), m.term.acted())
	}
}

// Without --yes nothing changes, on disk, in git or in qm's state, and what is
// said of a worker is what qm finish --dry-run says.
func TestCleanPlanChangesNothing(t *testing.T) {
	m := newCleanMachine(t)
	own, earlier := scratchpads(t, m)
	doneTabGone(t, m)
	id := "20261001-101010-aaaaaa"
	endedReview(t, id, up.ProjectID(m.root), "done")
	before := treeOf(t, m.roots(t)...)
	_, dry, _ := runQM("finish", "--dry-run", "w1")
	hasLine(t, dry, "remote branch o/r feature-x: would delete")
	for _, args := range [][]string{{"clean"}, {"clean", "--all"}} {
		code, out, errs := runQM(args...)
		if code != 0 || errs != "" {
			t.Errorf("%v: exit %d, err %q", args, code, errs)
		}
		hasLine(t, out, "worker w1: `qm finish --dry-run w1`\n"+dry, "would remove review folder "+id, "nothing was removed", padsLine)
		if n := strings.Count(out, own); n != 1 {
			t.Errorf("%v: the scratchpad is named %d times:\n%s", args, n, out)
		}
		if strings.Contains(out, earlier) {
			t.Errorf("%v: the plan lists scratchpad %s:\n%s", args, earlier, out)
		}
	}
	if after := treeOf(t, m.roots(t)...); after != before {
		t.Errorf("something changed:\nbefore\n%s\nafter\n%s", before, after)
	}
	code, out, errs := runQM("clean", "--yes")
	if code != 0 || errs != "" || isDirT(m.wt) || !padEmptied(own) || isDirT(reviewDir(t, id)) {
		t.Errorf("exit %d, err %q, out\n%s", code, errs, out)
	}
}

// commitFile commits the file f on m's branch, and has gh name that commit as
// the merged one.
func (m *finishMachine) commitFile(t *testing.T) {
	t.Helper()
	writeT(t, filepath.Join(m.wt, "f"), "a")
	finishGitT(t, m.wt, "add", "f")
	finishGitT(t, m.wt, "commit", "-q", "-m", "f")
	head := finishGitT(t, m.wt, "rev-parse", "HEAD")
	for key, out := range m.gh {
		m.gh[key] = strings.ReplaceAll(out, m.head, head)
	}
	m.head = head
}

func hideChange(t *testing.T, m *finishMachine) {
	t.Helper()
	finishGitT(t, m.wt, "update-index", "--assume-unchanged", "f")
	writeT(t, filepath.Join(m.wt, "f"), "b")
}

// What qm finish has no proof for, or qm clean does not take, was never to go:
// a line, and no failure.
func TestCleanLeavesWhatFinishRefuses(t *testing.T) {
	const noProof = "worker w1: left: "
	for name, tc := range map[string]struct {
		do   func(t *testing.T, m *finishMachine)
		want string
	}{
		"uncommitted file": {func(t *testing.T, m *finishMachine) { writeT(t, filepath.Join(m.wt, "new"), "x") }, ": left: 1 uncommitted or untracked file(s)"},
		"hidden change": {func(t *testing.T, m *finishMachine) {
			m.commitFile(t)
			hideChange(t, m)
		}, ": left: 1 tracked file(s) marked assume-unchanged"},
		"a lock": {func(t *testing.T, m *finishMachine) {
			finishGitT(t, m.root, "worktree", "lock", "--reason", "on loan", m.wt)
		}, ": left: it is locked (git worktree lock): on loan"},
		"not merged": {func(_ *testing.T, m *finishMachine) {
			for key := range m.gh {
				if strings.Contains(key, "--state all") {
					m.gh[key] = m.prs("OPEN")
				}
			}
		}, noProof + "pull request #7 of branch feature-x is still open"},
		"moved on": {func(t *testing.T, m *finishMachine) {
			finishGitT(t, m.wt, "commit", "-q", "--allow-empty", "-m", "later")
		}, "the branch moved"},
		"a process in it": {func(t *testing.T, m *finishMachine) {
			swap(t, &finishProcs, func(context.Context) ([]up.ProcCwd, error) {
				return []up.ProcCwd{{PID: 9, Cmd: "vim", Cwd: m.wt}}, nil
			})
		}, "it is the current folder of pid 9"},
		"it still runs": {func(t *testing.T, _ *finishMachine) {
			swap(t, &finishLive, func() (map[string]bool, error) { return map[string]bool{upWorkerID: true}, nil })
		}, "worker w1: still runs; `qm finish w1`"},
		"whether it runs is not read": {func(t *testing.T, _ *finishMachine) {
			swap(t, &finishLive, func() (map[string]bool, error) { return nil, errors.New("no list") })
		}, "the running sessions were not read: no list"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newCleanMachine(t)
			markDoneT(t, m)
			tc.do(t, m)
			for _, args := range [][]string{{"clean"}, {"clean", "--yes"}} {
				code, out, errs := runQM(args...)
				if code != 0 || errs != "" {
					t.Errorf("%v: exit %d, err %q", args, code, errs)
				}
				hasLine(t, out, tc.want, "in all: about 0 B")
			}
			if !isDirT(m.wt) || !m.branchThere(t) {
				t.Error("something went")
			}
		})
	}
}

// Something that was to go and did not is exit 1.
func TestCleanSaysAWorktreeThatStayed(t *testing.T) {
	m := newCleanMachine(t)
	markDoneT(t, m)
	run := finishRun
	swap(t, &finishRun, func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
		if strings.HasPrefix(strings.Join(args, " "), "worktree remove") { // locked after the last look
			finishGitT(t, m.root, "worktree", "lock", m.wt)
		}
		return run(ctx, dir, bin, args...)
	})
	code, out, errs := runQM("clean", "--yes")
	if code != 1 || errs != "" || !isDirT(m.wt) {
		t.Errorf("exit %d, err %q", code, errs)
	}
	hasLine(t, out, "worktree "+m.wt+": left: git worktree remove failed", "removed in all: about 0 B")
}

// qm finish looks for changes git does not show, in its last look too.
func TestFinishRefusesAHiddenChange(t *testing.T) {
	m := newCleanMachine(t)
	m.commitFile(t)
	looked, run := 0, finishRun
	swap(t, &finishRun, func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), " status ") && slices.Contains(args, "--ignored=matching") {
			if looked++; looked == 2 {
				hideChange(t, m)
			}
		}
		return run(ctx, dir, bin, args...)
	})
	code, out, errs := runQM("finish", "w1")
	if code != 0 || errs != "" || !isDirT(m.wt) || looked != 2 {
		t.Errorf("exit %d, err %q, looked %d times", code, errs, looked)
	}
	hasLine(t, out, "worktree "+m.wt+": left: 1 tracked file(s) marked assume-unchanged")
}

// A worker of the name that starts after qm clean picked the one marked done:
// nothing is changed for either, and that is exit 1.
func TestCleanSeesANewWorkerOfTheName(t *testing.T) {
	for name, tc := range map[string]struct {
		hook func(t *testing.T, spawned func())
		want string
	}{
		"before the call": {func(t *testing.T, spawned func()) {
			live := finishLive
			swap(t, &finishLive, func() (map[string]bool, error) { spawned(); return live() })
		}, "the newest worker w1 is another session now"},
		"between the selection and the lock": {func(t *testing.T, spawned func()) {
			run := finishRun
			swap(t, &finishRun, func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
				if strings.Contains(strings.Join(args, " "), "--state open") {
					spawned()
				}
				return run(ctx, dir, bin, args...)
			})
		}, "session " + upFreshID + " is not marked done"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newCleanMachine(t)
			own, earlier := scratchpads(t, m)
			doneTabGone(t, m)
			diskRunner := finishRun // the listing's own calls are before the pick
			swap(t, &diskRun, func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
				return diskRunner(ctx, dir, bin, args...)
			})
			before, calls, spawned := loadProject(t, m.root), len(m.term.acted()), false
			tc.hook(t, func() {
				if spawned {
					return
				}
				spawned = true
				if err := declog.Append(route.Record{
					Time: time.Now().UTC(), Kind: "worker", Name: "w1", Cwd: m.wt, Branch: "feature-x", Project: m.root,
					UpProject: up.ProjectID(m.root), ClaudeSession: upFreshID,
					Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
				}); err != nil {
					t.Fatal(err)
				}
				m.fixture(t, "coord.jsonl", filepath.Join(m.claude, "projects", "p", upFreshID+".jsonl")) // it ran
			})
			code, out, errs := runQM("clean", "--yes")
			if code != 1 || errs != "" || !spawned {
				t.Errorf("exit %d, err %q, spawned %v", code, errs, spawned)
			}
			hasLine(t, out, "worker w1: left: "+tc.want, "removed in all: about 0 B")
			now := loadProject(t, m.root)
			if !isDirT(m.wt) || !m.branchThere(t) || !m.remoteThere(t) || len(m.term.acted()) != calls ||
				len(now.Done) != len(before.Done) || !now.Done[upWorkerID].Equal(before.Done[upWorkerID]) {
				t.Errorf("something changed: %v, was %v", now.Done, before.Done)
			}
			padKept(t, own, earlier)
		})
	}
}

// The session qm clean looked at is the one it finishes: a later one of the
// name is not taken for it, marked done or not.
func TestCleanFinishesOnlyTheSessionItLookedAt(t *testing.T) {
	for _, args := range [][]string{{"clean"}, {"clean", "--yes"}} {
		m := newCleanMachine(t)
		doneTabGone(t, m)
		other, added := m.secondWorktree(t), false
		live, calls := finishLive, len(m.term.acted())
		swap(t, &finishLive, func() (map[string]bool, error) {
			if !added {
				added = true
				m.laterDone(t, other)
			}
			return live()
		})
		code, out, errs := runQM(args...)
		if code != 1 || errs != "" || !added {
			t.Errorf("%v: exit %d, err %q, added %v", args, code, errs, added)
		}
		hasLine(t, out, "worker w1: left: the newest worker w1 is another session now", "in all: about 0 B")
		if !isDirT(m.wt) || !isDirT(other) || !m.branchThere(t) || !m.remoteThere(t) || len(m.term.acted()) != calls ||
			finishGitT(t, m.root, "branch", "--list", "other") == "" {
			t.Errorf("%v: something went:\n%s", args, out)
		}
	}
}

// One that comes after the selection is found under the project's lock, and ends
// the call there: no step of qm finish follows.
func TestCleanStopsAtAnotherSessionUnderTheLock(t *testing.T) {
	m := newCleanMachine(t)
	own, earlier := scratchpads(t, m)
	doneTabGone(t, m)
	other, before := m.secondWorktree(t), loadProject(t, m.root)
	calls, added := len(m.term.acted()), false
	var after []string
	run := finishRun
	swap(t, &diskRun, up.DirRunner(run)) // the listing's own calls are before the selection
	swap(t, &finishRun, func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
		line := strings.Join(args, " ")
		if added {
			after = append(after, line)
		}
		if !added && strings.Contains(line, "--state open") {
			added = true
			m.laterDone(t, other)
		}
		return run(ctx, dir, bin, args...)
	})
	code, out, errs := runQM("clean", "--yes")
	if code != 1 || errs != "" || !added {
		t.Errorf("exit %d, err %q, added %v", code, errs, added)
	}
	hasLine(t, out, "worker w1: left: the newest worker w1 is session "+upFreshID+" now, not "+upWorkerID+": nothing marked", "removed in all: about 0 B")
	if strings.Contains(out, "main checkout") || slices.ContainsFunc(after, func(line string) bool { return strings.Contains(line, "pull") }) {
		t.Errorf("went on, ran %q:\n%s", after, out)
	}
	now := loadProject(t, m.root)
	if !isDirT(m.wt) || !isDirT(other) || !m.branchThere(t) || !m.remoteThere(t) || len(m.term.acted()) != calls ||
		len(now.Done) != len(before.Done)+1 || !now.Done[upWorkerID].Equal(before.Done[upWorkerID]) {
		t.Errorf("something changed: %v, was %v", now.Done, before.Done)
	}
	padKept(t, own, earlier)
}

// laterDone adds a later session of w1 that ran in the worktree other, on the
// branch of that name, and is marked done.
func (m *finishMachine) laterDone(t *testing.T, other string) {
	t.Helper()
	if err := declog.Append(route.Record{
		Time: time.Now().UTC(), Kind: "worker", Name: "w1", Cwd: other, Branch: "other", Project: m.root,
		UpProject: up.ProjectID(m.root), ClaudeSession: upFreshID,
		Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}},
	}); err != nil {
		t.Fatal(err)
	}
	m.fixture(t, "coord.jsonl", filepath.Join(m.claude, "projects", "p", upFreshID+".jsonl")) // it ran
	p := loadProject(t, m.root)
	p.Done[upFreshID] = time.Now().UTC()
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
}

// With no session to compare, a caller that must not mark gets a refusal.
func TestFinishOneRefusesNoExpectedSession(t *testing.T) {
	m := newCleanMachine(t)
	doneTabGone(t, m)
	for _, dry := range []bool{true, false} {
		var out, errs strings.Builder
		removed, err := finishOne(&out, &errs, loadProject(t, m.root), m.root, "w1", dry, true, "")
		if !errors.As(err, new(otherSession)) || removed != "" || out.String() != "" || !isDirT(m.wt) || !m.branchThere(t) {
			t.Errorf("dry %v: removed %q, err %v, out %q", dry, removed, err, out.String())
		}
	}
}

// A later attempt of the name that never ran is one qm finish would mark: the
// plan says so as the removal would.
func TestCleanLeavesAWorkerWithAnUnmarkedAttempt(t *testing.T) {
	m := newCleanMachine(t)
	own, _ := scratchpads(t, m)
	markDoneT(t, m)
	unconfirmedAttempt(t, m, own)
	for _, args := range [][]string{{"clean"}, {"clean", "--yes"}} {
		code, out, _ := runQM(args...)
		if code != 1 || !isDirT(m.wt) || !m.remoteThere(t) {
			t.Errorf("%v: exit %d", args, code)
		}
		hasLine(t, out, "worker w1: left: session "+unconfirmedID+" is not marked done")
	}
}

// A worktree qm has no worker for is never touched, merged and clean as it may
// be; --yes prunes the entry whose folder is gone.
func TestCleanNeverTouchesAWorktreeWithNoWorker(t *testing.T) {
	m := newCleanMachine(t)
	markDoneT(t, m)
	other, stale := m.secondWorktree(t), filepath.Join(filepath.Dir(m.wt), "stale")
	finishGitT(t, m.root, "worktree", "add", "-q", "--detach", stale)
	if err := os.RemoveAll(stale); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runQM("clean", "--yes")
	if code != 0 || errs != "" || !isDirT(other) || isDirT(m.wt) {
		t.Errorf("exit %d, err %q, out\n%s", code, errs, out)
	}
	hasLine(t, out, "left worktree "+other+", ", "no worker of qm owns it", "worktree remove "+other+"`", "pruned 1 worktree entry(ies) of "+m.root+": "+stale)
	if listed(t, m.root, stale) {
		t.Error("the stale entry was not pruned")
	}
}

// secondWorktree is a merged and clean worktree beside m's.
func (m *finishMachine) secondWorktree(t *testing.T) string {
	t.Helper()
	other := filepath.Join(filepath.Dir(m.wt), "other")
	finishGitT(t, m.root, "worktree", "add", "-q", "-b", "other", other, "feature-x")
	for key, out := range m.gh {
		m.gh[strings.Replace(key, "feature-x", "other", 1)] = out
	}
	return other
}

// A hand-started worker with no session id is not taken, whatever is marked,
// and its worktree gets no git command as advice.
func TestCleanLeavesAWorkerWithNoSession(t *testing.T) {
	m := newCleanMachine(t)
	other := m.secondWorktree(t)
	p := loadProject(t, m.root)
	p.Adopted = map[string]up.AdoptedSession{"": {Name: "w9", Cwd: other}}
	p.Done = map[string]time.Time{"": time.Now()}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runQM("clean", "--yes")
	if code != 0 || errs != "" || !isDirT(other) {
		t.Errorf("exit %d, err %q", code, errs)
	}
	hasLine(t, out, "left worktree "+other+", ", "worker w9: no session id is recorded for it")
	if strings.Contains(out, "worktree remove") {
		t.Errorf("it advises a git command:\n%s", out)
	}
}

func reviewDir(t *testing.T, id string) string { return filepath.Join(stateDirT(t), "reviews", id) }

// endedReview is oldReview with a status.
func endedReview(t *testing.T, id, project, status string) {
	t.Helper()
	oldReview(t, id, project)
	writeT(t, filepath.Join(reviewDir(t, id), "status"), status+"\n")
	ageT(t, id, 40)
}

func ageT(t *testing.T, id string, days int) {
	t.Helper()
	at := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	for _, path := range []string{"job.json", "status", "."} {
		if err := os.Chtimes(filepath.Join(reviewDir(t, id), path), at, at); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func writeT(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func configPathT(t *testing.T) string {
	t.Helper()
	path, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCleanTakesOnlyOldEndedReviewsOfTheProject(t *testing.T) {
	m := newCleanMachine(t)
	id := up.ProjectID(m.root)
	goes := []string{"20261001-101010-aaaaaa", "20261001-101010-aaaaab"}
	endedReview(t, goes[0], id, "done")
	endedReview(t, goes[1], id, "failed")
	stays := map[string]string{
		"20261001-101010-bbbbbb": "running", "20261001-101010-bbbbbc": "", "20261001-101010-bbbbbd": "young",
		"20261001-101010-bbbbbe": "elsewhere", "notes": "off-pattern", "20261001-101010-bbbbbf": "nobody's",
		"20261001-101010-bbbbca": "a copy",
	}
	for dir, what := range stays {
		switch what {
		case "":
			oldReview(t, dir, id)
		case "young":
			endedReview(t, dir, id, "done")
			ageT(t, dir, 20)
		case "elsewhere":
			endedReview(t, dir, "other-00000000", "done")
		case "nobody's":
			endedReview(t, dir, "", "done")
		case "a copy":
			endedReview(t, dir, id, "done")
			writeT(t, filepath.Join(reviewDir(t, dir), "job.json"), fmt.Sprintf(`{"id":%q,"up_project":%q}`, goes[0], id))
			ageT(t, dir, 40)
		case "running":
			endedReview(t, dir, id, what)
		default:
			endedReview(t, dir, id, "done")
		}
	}
	writeT(t, configPathT(t), `{"clean":{"reviews_days":0}}`)
	if code, out, _ := runQM("clean", "--yes"); code != 0 || !isDirT(reviewDir(t, goes[0])) {
		t.Errorf("reviews_days 0: exit %d, out\n%s", code, out)
	}
	writeT(t, configPathT(t), `{"clean":{"reviews_days":-1}}`)
	if code, out, _ := runQM("clean", "--yes"); code != 0 || !isDirT(reviewDir(t, goes[0])) || !strings.Contains(out, "clean.reviews_days is -1") {
		t.Errorf("reviews_days -1: exit %d, out\n%s", code, out)
	}
	writeT(t, configPathT(t), `{}`)
	code, out, errs := runQM("clean", "--yes")
	if code != 0 || errs != "" {
		t.Errorf("exit %d, err %q", code, errs)
	}
	for _, dir := range goes {
		hasLine(t, out, "removing review folder "+dir+", about ", "removed review folder "+dir+", about ")
		if isDirT(reviewDir(t, dir)) {
			t.Errorf("%s stayed", dir)
		}
	}
	for dir, what := range stays {
		if !isDirT(reviewDir(t, dir)) {
			t.Errorf("%s (%s) went", dir, what)
		}
	}
	hasLine(t, out, `20261001-101010-bbbbbb: its status is "running"`, "20261001-101010-bbbbbc: its status was not read", "1 review folder(s) are left: written in the last 30 days",
		"1 review folder(s) are left: of no project qm can name", `20261001-101010-bbbbca: its job file is of review "`+goes[0]+`"`)
}

// The project of the folder, or QM_PROJECT_ID's, is the one cleaned; --all
// takes each whose folder is there, and the old reviews of any project or none.
func TestCleanAll(t *testing.T) {
	m := newCleanMachine(t)
	markDoneT(t, m) // the first run without --all takes its worktree
	second, wt := mergedSecond(t, m)
	gone, _ := secondProject(t)
	review, goneReview, nobodys, runs := "20261001-101010-aaaaaa", "20261001-101010-bbbbbb", "20261001-101010-cccccc", "20261001-101010-dddddd"
	endedReview(t, review, up.ProjectID(second), "done")
	endedReview(t, goneReview, up.ProjectID(gone), "done")
	endedReview(t, nobodys, "", "failed")
	endedReview(t, runs, "", "running")
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QM_PROJECT_ID", up.ProjectID(gone))
	code, out, _ := runQM("clean", "--yes")
	if code != 0 || !strings.Contains(out, "is skipped, its review folders too") || !isDirT(reviewDir(t, goneReview)) {
		t.Errorf("the gone project: exit %d, out\n%s", code, out)
	}
	t.Setenv("QM_PROJECT_ID", "")
	if _, out, _ = runQM("clean", "--yes"); !strings.Contains(out, "2 review folder(s) are left: of no project qm can name") || !isDirT(reviewDir(t, nobodys)) {
		t.Errorf("one project: out\n%s", out)
	}
	_, out, _ = runQM("clean", "--all")
	hasLine(t, out, "would remove review folder "+review, "would remove review folder "+goneReview, "would remove review folder "+nobodys,
		"1 of the review folders that would go are of no project")
	code, out, errs := runQM("clean", "--all", "--yes")
	if code != 0 || errs != "" {
		t.Errorf("exit %d, err %q", code, errs)
	}
	hasLine(t, out, "project proj in "+m.root, "project second in "+second, "left worktree "+wt+", ", "not marked done",
		"project "+gone+" is skipped", "1 of the review folders that went are of no project", runs+`: its status is "running"`)
	if isDirT(m.wt) || !isDirT(wt) || !isDirT(reviewDir(t, runs)) {
		t.Errorf("out\n%s", out)
	}
	for _, id := range []string{review, goneReview, nobodys} {
		if n := strings.Count(out, "removed review folder "+id); n != 1 || isDirT(reviewDir(t, id)) {
			t.Errorf("%s: removed %d times", id, n)
		}
	}
}

// A reservation that does not read stops the worktrees, as it does qm finish,
// and not the reviews.
func TestCleanGoesOnPastABadReservation(t *testing.T) {
	m := newCleanMachine(t)
	markDoneT(t, m)
	writeT(t, filepath.Join(stateDirT(t), "spawning", handedOffID+".json"), "{")
	id := "20261001-101010-aaaaaa"
	endedReview(t, id, up.ProjectID(m.root), "done")
	code, out, errs := runQM("clean", "--yes")
	if code != 0 || !strings.Contains(errs, "a worker being started is left out: ") || !isDirT(m.wt) || isDirT(reviewDir(t, id)) {
		t.Errorf("exit %d, err %q, out\n%s", code, errs, out)
	}
	hasLine(t, out, "left worktree "+m.wt+", ", "a worker being started was not read")
	if strings.Contains(out, "worktree remove") {
		t.Errorf("it advises a git command:\n%s", out)
	}
}

func TestCleanUsage(t *testing.T) {
	newCleanMachine(t)
	for _, args := range [][]string{{"clean", "w1"}, {"clean", "--force"}} {
		if code, _, errs := runQM(args...); code != 2 || !strings.Contains(errs, "usage:") {
			t.Errorf("%v: exit %d, err %q", args, code, errs)
		}
	}
	swap(t, &upWorkDir, func() (string, error) { return t.TempDir(), nil })
	if code, _, errs := runQM("clean"); code != 2 || !strings.Contains(errs, "--all takes every project") {
		t.Errorf("outside a project: exit %d, err %q", code, errs)
	}
}

func listed(t *testing.T, root, dir string) bool {
	t.Helper()
	return slices.Contains(strings.Split(finishGitT(t, root, "worktree", "list", "--porcelain"), "\n"), "worktree "+dir)
}

// staleEntry is a worktree beside m's whose folder is removed after do; args are
// git worktree add's.
func (m *finishMachine) staleEntry(t *testing.T, name string, do func(dir string), args ...string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(m.wt), name)
	finishGitT(t, m.root, append(append([]string{"worktree", "add", "-q"}, args...), dir)...)
	if do != nil {
		do(dir)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The plan names the entries whose folder is gone and runs no prune; --yes
// prunes them, and a second run has nothing to say of them.
func TestCleanPrunesTheGoneEntries(t *testing.T) {
	m := newDiskMachine(t)
	a := m.staleEntry(t, "stale-a", nil, "-b", "a")
	b := m.staleEntry(t, "stale-b", nil, "--detach")
	var pruned []string
	run := pruneRun
	swap(t, &pruneRun, func(ctx context.Context, dir, bin string, args ...string) (string, error) {
		pruned = append(pruned, dir+": "+bin+" "+strings.Join(args, " "))
		if _, bounded := ctx.Deadline(); !bounded {
			t.Error("the prune has no bound")
		}
		return run(ctx, dir, bin, args...)
	})
	code, out, errs := runQM("clean")
	if code != 0 || errs != "" || len(pruned) != 0 || !listed(t, m.root, a) || !listed(t, m.root, b) {
		t.Fatalf("exit %d, err %q, pruned %v, out\n%s", code, errs, pruned, out)
	}
	hasLine(t, out, "would prune 2 worktree entry(ies) whose folder is gone, of "+m.root+": "+a+", "+b+" (was at ", " (git worktree prune)")

	code, out, errs = runQM("clean", "--yes")
	if code != 0 || errs != "" || listed(t, m.root, a) || listed(t, m.root, b) || !slices.Equal(pruned, []string{m.root + ": git worktree prune"}) {
		t.Fatalf("exit %d, err %q, pruned %v, out\n%s", code, errs, pruned, out)
	}
	hasLine(t, out, "pruned 2 worktree entry(ies) of "+m.root+": "+a+", "+b+" (was at ", "removed in all: about 0 B of worktrees and review folders")

	code, out, errs = runQM("clean", "--yes")
	if code != 0 || errs != "" || strings.Contains(out, "prune") || strings.Contains(out, "stale-") || len(pruned) != 1 {
		t.Errorf("exit %d, err %q, pruned %v, out\n%s", code, errs, pruned, out)
	}
}

// One entry git would prune with something to lose leaves every entry of the
// repository: the prune takes them all.
func TestCleanLeavesEntriesAPruneCouldLoseFrom(t *testing.T) {
	for name, tc := range map[string]struct {
		set func(t *testing.T, m *finishMachine) string
		why string
	}{
		"a prunable entry whose folder is there": {func(t *testing.T, m *finishMachine) string {
			there := m.secondWorktree(t)
			if err := os.Remove(filepath.Join(there, ".git")); err != nil {
				t.Fatal(err)
			}
			return there
		}, "too, whose folder is there"},
		"a head nothing contains": {func(t *testing.T, m *finishMachine) string {
			return m.staleEntry(t, "lonely", func(dir string) { finishGitT(t, dir, "commit", "-q", "--allow-empty", "-m", "only here") }, "--detach")
		}, "no branch, remote branch or tag contains"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newDiskMachine(t)
			gone, other := m.staleEntry(t, "stale", nil, "-b", "a"), tc.set(t, m)
			swap(t, &pruneRun, func(context.Context, string, string, ...string) (string, error) {
				t.Error("pruned")
				return "", nil
			})
			for _, args := range [][]string{{"clean"}, {"clean", "--yes"}} {
				code, out, errs := runQM(args...)
				if code != 0 || errs != "" || strings.Contains(out, "would prune") || !listed(t, m.root, gone) {
					t.Errorf("%v: exit %d, err %q, out\n%s", args, code, errs, out)
				}
				hasLine(t, out, "left worktree entries whose folder is gone, of "+m.root+": ", gone, other, tc.why)
			}
		})
	}
}

// git does not call a locked entry prunable: it stays, and that is no failure.
func TestCleanLeavesALockedEntry(t *testing.T) {
	m := newDiskMachine(t)
	locked := m.staleEntry(t, "locked", func(dir string) { finishGitT(t, m.root, "worktree", "lock", dir) }, "-b", "l")
	gone := m.staleEntry(t, "stale", nil, "-b", "a")
	code, out, errs := runQM("clean", "--yes")
	if code != 0 || errs != "" || !listed(t, m.root, locked) || listed(t, m.root, gone) {
		t.Fatalf("exit %d, err %q, out\n%s", code, errs, out)
	}
	hasLine(t, out, "pruned 1 worktree entry(ies) of "+m.root+": "+gone)
	if strings.Contains(out, "left worktree entries") {
		t.Errorf("out\n%s", out)
	}
}

// git exits 0 when it could not delete an entry, and says so on standard error:
// what counts is whether the entry is still listed.
func TestCleanSaysAPruneThatFailed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a folder with no write permission")
	}
	m := newDiskMachine(t)
	gone := m.staleEntry(t, "stale", nil, "-b", "a")
	stuck := m.staleEntry(t, "stuck", nil, "-b", "b")
	admin := filepath.Join(m.root, ".git", "worktrees", "stuck")
	if err := os.Chmod(admin, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(admin, 0o700) })
	code, out, errs := runQM("clean", "--yes")
	if code != 1 || errs != "" || listed(t, m.root, gone) || !listed(t, m.root, stuck) {
		t.Fatalf("exit %d, err %q, out\n%s", code, errs, out)
	}
	hasLine(t, out, "pruned 1 worktree entry(ies) of "+m.root+": "+gone+"\n", "left worktree entries whose folder is gone, of "+m.root+": "+stuck+": ", "failed to delete", "removed in all: ")

	swap(t, &pruneRun, func(context.Context, string, string, ...string) (string, error) {
		return "", errors.New("git: no prune today")
	})
	code, out, errs = runQM("clean", "--yes")
	if code != 1 || errs != "" || !listed(t, m.root, stuck) {
		t.Fatalf("exit %d, err %q, out\n%s", code, errs, out)
	}
	hasLine(t, out, "left worktree entries whose folder is gone, of "+m.root+": "+stuck+": ", "git: no prune today")
}

// qm disk says what qm clean would do, and does none of it.
func TestDiskPrunesNothing(t *testing.T) {
	m := newDiskMachine(t)
	gone := m.staleEntry(t, "stale", nil, "--detach")
	before := treeOf(t, m.root)
	code, out, errs := runQM("disk")
	if code != 0 || errs != "" || !listed(t, m.root, gone) || treeOf(t, m.root) != before {
		t.Fatalf("exit %d, err %q, out\n%s", code, errs, out)
	}
	hasLine(t, out, gone, "`qm clean --yes` prunes them")
}

// git exits 0 when it took an entry's files and could not remove its folder:
// what it said makes the run fail, whatever it still lists.
func TestCleanSaysAPruneThatLeftAFolderBehind(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a folder with no write permission")
	}
	m := newDiskMachine(t)
	gone := m.staleEntry(t, "stale", nil, "-b", "a")
	all := filepath.Join(m.root, ".git", "worktrees")
	if err := os.Chmod(all, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(all, 0o700) })
	code, out, errs := runQM("clean", "--yes")
	if code != 1 || errs != "" || listed(t, m.root, gone) {
		t.Fatalf("exit %d, err %q, out\n%s", code, errs, out)
	}
	hasLine(t, out, "pruned 1 worktree entry(ies) of "+m.root+": "+gone, "`git worktree prune` said: error: failed to delete")
}

// The second look is of the same repository, or nothing is pruned.
func TestCleanPrunesOnlyTheRepositoryItLookedAt(t *testing.T) {
	m := newDiskMachine(t)
	gone := m.staleEntry(t, "stale", nil, "-b", "a")
	swap(t, &pruneRun, func(context.Context, string, string, ...string) (string, error) {
		t.Error("pruned")
		return "", nil
	})
	// As a repository whose .git was moved away: git finds the one around it.
	inside := filepath.Join(m.root, "nested")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	c := &cleaner{yes: true, stdout: &out, stderr: &out}
	c.prune(up.GonePrune{Main: inside, Entries: up.GoneEntries{{Path: gone, Name: gone}}})
	if !c.failed || !listed(t, m.root, gone) {
		t.Errorf("failed %v, out\n%s", c.failed, out.String())
	}
	hasLine(t, out.String(), "left worktree entries whose folder is gone, of "+inside+": ", "is another repository now")
}
