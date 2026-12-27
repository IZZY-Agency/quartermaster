package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// treeOf is every path below the roots with its mode, time and content.
func treeOf(t *testing.T, roots ...string) string {
	t.Helper()
	var b strings.Builder
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "%s %s %s", path, info.Mode(), info.ModTime().Format(time.RFC3339Nano))
			if info.Mode().IsRegular() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				fmt.Fprintf(&b, " %x", sha256.Sum256(data))
			}
			b.WriteByte('\n')
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

// newDiskMachine is a finishMachine whose only temporary folder is
// CLAUDE_CODE_TMPDIR, never the machine's own, and whose gh answers qm disk.
func newDiskMachine(t *testing.T) *finishMachine {
	t.Helper()
	m := newFinishMachine(t)
	t.Setenv("CLAUDE_CODE_TMPDIR", t.TempDir())
	swap(t, &diskTemps, func() []string { return []string{os.Getenv("CLAUDE_CODE_TMPDIR")} })
	swap(t, &diskRun, func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
		if bin == "git" {
			return up.ExecRead(ctx, dir, bin, args...)
		}
		return finishRun(ctx, dir, bin, args...)
	})
	return m
}

// oldReview makes a review folder of project id last written 40 days ago.
func oldReview(t *testing.T, name, id string) {
	t.Helper()
	dir := filepath.Join(stateDirT(t), "reviews", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(dir, "job.json")
	if err := os.WriteFile(job, fmt.Appendf(nil, `{"id":%q,"repo":"/gone","up_project":%q}`, name, id), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-40 * 24 * time.Hour)
	for _, path := range []string{job, dir} {
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func stateDirT(t *testing.T) string {
	t.Helper()
	state, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// secondProject is another recorded project with an extra worktree.
func secondProject(t *testing.T) (root, wt string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, wt = filepath.Join(base, "second"), filepath.Join(base, "second-wt")
	finishGitT(t, base, "init", "-q", "-b", "main", root)
	finishGitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	finishGitT(t, root, "worktree", "add", "-q", "-b", "other", wt)
	if err := up.Save(up.Project{ID: up.ProjectID(root), Root: root, Launcher: "agterm"}); err != nil {
		t.Fatal(err)
	}
	return root, wt
}

// The worktree is merged and clean, and git has a filesystem monitor to start
// and an index to refresh.
func TestDiskChangesNothing(t *testing.T) {
	m := newDiskMachine(t)
	own, earlier := scratchpads(t, m)
	oldReview(t, "20261001-101010-aaaaaa", up.ProjectID(m.root))
	at := time.Now().Add(-time.Hour) // the index's record of them is stale
	for name := range strings.SplitSeq(finishGitT(t, m.wt, "ls-files"), "\n") {
		if err := os.Chtimes(filepath.Join(m.wt, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	hook, ran := filepath.Join(t.TempDir(), "monitor"), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+ran+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	finishGitT(t, m.root, "config", "core.fsmonitor", hook)
	roots := []string{m.root, m.wt, m.origin, stateDirT(t), os.Getenv("CLAUDE_CODE_TMPDIR")}
	before := treeOf(t, roots...)
	for _, args := range [][]string{{"disk"}, {"disk", "--all"}} {
		code, out, errs := runQM(args...)
		if code != 0 || errs != "" {
			t.Errorf("%v: exit %d, err %q", args, code, errs)
		}
		for _, want := range []string{"1 extra worktree(s) in 1 repository(ies): ", m.wt + ": merged and clean (pull request #7", "`qm finish w1`",
			own + ": worker w1", earlier + ": an earlier session of worker w1", "1 of them last written more than 30 days ago: ", "in all: "} {
			if !strings.Contains(out, want) {
				t.Errorf("%v: out lacks %q:\n%s", args, want, out)
			}
		}
	}
	if after := treeOf(t, roots...); after != before {
		t.Errorf("something changed:\nbefore\n%s\nafter\n%s", before, after)
	}
	if _, err := os.Lstat(ran); err == nil {
		t.Error("git ran the filesystem monitor")
	}
}

// mergedSecond gives secondProject's worktree a merged pull request, and a
// worker of its own named w1.
func mergedSecond(t *testing.T, m *finishMachine) (root, wt string) {
	t.Helper()
	root, wt = secondProject(t)
	finishGitT(t, wt, "commit", "-q", "--allow-empty", "-m", "other")
	head := finishGitT(t, wt, "rev-parse", "HEAD")
	for key, out := range m.gh {
		if strings.Contains(key, "--head feature-x") {
			m.gh[strings.Replace(key, "feature-x", "other", 1)] = strings.ReplaceAll(out, m.head, head)
		}
	}
	const sid = "00000000-0000-4000-8000-0000000000b2"
	if err := declog.Append(route.Record{Time: time.Now().UTC().Add(-time.Hour), Kind: "worker", Name: "w1", Cwd: wt, Branch: "other", Project: root,
		UpProject: up.ProjectID(root), ClaudeSession: sid, Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}}}); err != nil {
		t.Fatal(err)
	}
	m.fixture(t, "coord.jsonl", filepath.Join(m.claude, "projects", "p2", sid+".jsonl"))
	return root, wt
}

func lineOf(t *testing.T, out, name string) string {
	t.Helper()
	for line := range strings.Lines(out) {
		if strings.Contains(line, name+": ") {
			return line
		}
	}
	t.Fatalf("no line of %s:\n%s", name, out)
	return ""
}

// The report is of the project qm finish acts in, and names a worker only
// there: two projects have one named w1.
func TestDiskIsOfTheProjectFinishActsIn(t *testing.T) {
	m := newDiskMachine(t)
	second, wt := mergedSecond(t, m)
	_, out, _ := runQM("disk")
	if !strings.HasPrefix(out, "project proj in "+m.root+"\n") || !strings.Contains(lineOf(t, out, m.wt), "`qm finish w1`") || strings.Contains(out, wt+": ") {
		t.Errorf("the folder's project:\n%s", out)
	}
	_, out, _ = runQM("disk", "--all")
	if !strings.HasPrefix(out, "every recorded project; `qm finish` acts in project proj in "+m.root+"\n") || !strings.Contains(lineOf(t, out, m.wt), "`qm finish w1`") ||
		strings.Contains(lineOf(t, out, wt), "qm finish") || !strings.Contains(lineOf(t, out, wt), "`qm disk` in "+second+" names the command") {
		t.Errorf("all of them:\n%s", out)
	}
	t.Setenv("QM_PROJECT_ID", up.ProjectID(second))
	_, out, _ = runQM("disk")
	if !strings.HasPrefix(out, "project second in "+second+" (QM_PROJECT_ID)\n") || !strings.Contains(lineOf(t, out, wt), "`qm finish w1`") || strings.Contains(out, m.wt+": ") {
		t.Errorf("the variable's project:\n%s", out)
	}
	_, out, _ = runQM("disk", "--all")
	if !strings.Contains(lineOf(t, out, wt), "`qm finish w1`") || strings.Contains(lineOf(t, out, m.wt), "qm finish") ||
		!strings.Contains(lineOf(t, out, m.wt), "`qm disk` in "+m.root+", without QM_PROJECT_ID, names the command") {
		t.Errorf("all of them, with the variable:\n%s", out)
	}
	t.Setenv("QM_PROJECT_ID", "p-that-names-none")
	_, out, _ = runQM("disk", "--all")
	if !strings.Contains(lineOf(t, out, m.wt), "`qm disk` in "+m.root+", without QM_PROJECT_ID, names the command") {
		t.Errorf("a variable that names no project:\n%s", out)
	}
}

// qm finish passes over a later session of the name that never ran, and takes
// a later one that did.
func TestDiskNamesTheWorkerFinishPicks(t *testing.T) {
	m := newDiskMachine(t)
	const sid = "00000000-0000-4000-8000-0000000000b3"
	if err := declog.Append(route.Record{Time: time.Now().UTC().Add(time.Minute), Kind: "worker", Name: "w1", Cwd: m.root, Branch: "main", Project: m.root,
		UpProject: up.ProjectID(m.root), ClaudeSession: sid, Decision: &route.Decision{Kind: "worker", Tier: route.Tier{Model: "sonnet", Effort: "low"}}}); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runQM("disk"); !strings.Contains(lineOf(t, out, m.wt), "`qm finish w1`") {
		t.Errorf("a session that never ran:\n%s", out)
	}
	m.fixture(t, "coord.jsonl", filepath.Join(m.claude, "projects", "p", sid+".jsonl"))
	if _, out, _ := runQM("disk"); !strings.Contains(lineOf(t, out, m.wt), "worktree remove "+m.wt+"`") || strings.Contains(out, "qm finish w1") {
		t.Errorf("a later one that ran:\n%s", out)
	}
}

// git can be told in the user's config to write a trace of every command.
func TestDiskWritesNoGitTrace(t *testing.T) {
	m := newDiskMachine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	traces := filepath.Join(home, "traces")
	if err := os.Mkdir(traces, 0o700); err != nil {
		t.Fatal(err)
	}
	config := ""
	for _, target := range []string{"normalTarget", "eventTarget", "perfTarget"} {
		config += "[trace2]\n\t" + target + " = " + filepath.Join(traces, target) + "\n"
	}
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runQM("disk"); !strings.Contains(out, m.wt+": merged and clean") {
		t.Errorf("out %q", out)
	}
	if left, _ := os.ReadDir(traces); len(left) > 0 {
		t.Errorf("git wrote %v", left)
	}
	if finishGitT(t, m.root, "status"); len(treeOf(t, traces)) < 200 {
		t.Error("git writes no trace here: the test shows nothing")
	}
}

func TestDiskAllTakesEveryProject(t *testing.T) {
	m := newDiskMachine(t)
	second, wt := secondProject(t)
	oldReview(t, "20261001-101010-aaaaaa", up.ProjectID(second))
	_, out, _ := runQM("disk")
	if !strings.Contains(out, m.wt+": ") || strings.Contains(out, wt+": ") || !strings.Contains(out, "1 more are of other projects") {
		t.Errorf("disk:\n%s", out)
	}
	_, out, _ = runQM("disk", "--all")
	if !strings.Contains(out, "2 extra worktree(s) in 2 repository(ies)") || !strings.Contains(out, m.wt+": ") || !strings.Contains(out, wt+": ") {
		t.Errorf("disk --all:\n%s", out)
	}
	if err := os.RemoveAll(second); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runQM("disk", "--all")
	if code != 0 || !strings.Contains(out, "1 project(s) whose folder is gone") || !strings.Contains(out, second+": ") || !strings.Contains(out, m.wt+": ") || strings.Contains(out, wt+": ") {
		t.Errorf("with a project gone: exit %d\n%s", code, out)
	}
}

// One reservation that does not read is said, and the rest goes on. qm finish
// would stop at it, so it is not advised.
func TestDiskGoesOnPastABadReservation(t *testing.T) {
	m := newDiskMachine(t)
	dir := filepath.Join(stateDirT(t), "spawning")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, handedOffID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"disk"}, {"disk", "--all"}} {
		code, out, errs := runQM(args...)
		if code != 0 || !strings.Contains(errs, "a worker being started is left out: ") || !strings.Contains(lineOf(t, out, m.wt), "worktree remove "+m.wt+"`") {
			t.Errorf("%v: exit %d, err %q, out\n%s", args, code, errs, out)
		}
	}
}

func TestDiskUsage(t *testing.T) {
	newUpMachine(t)
	for _, args := range [][]string{{"disk", "x"}, {"disk", "--yes"}} {
		if code, _, errs := runQM(args...); code != 2 || !strings.Contains(errs, "usage:") {
			t.Errorf("%v: exit %d, err %q", args, code, errs)
		}
	}
	if code, _, errs := runQM("disk"); code != 2 || !strings.Contains(errs, "no qm up project here") || !strings.Contains(errs, "--all") {
		t.Errorf("no project: exit %d, err %q", code, errs)
	}
	if code, _, _ := runQM("disk", "--help"); code != 0 {
		t.Errorf("--help: exit %d", code)
	}
}

func TestDiskSaysWhatItMeasuresInATerminal(t *testing.T) {
	newDiskMachine(t)
	swap(t, &diskTerminal, func() bool { return true })
	if _, _, errs := runQM("disk"); !strings.HasPrefix(errs, "qm disk: looking for the repositories\n") || !strings.Contains(errs, "measuring the worktrees") || strings.Count(errs, "measuring ") != 7 {
		t.Errorf("err %q", errs)
	}
}

func TestDiskCountsScratchpadsWithNoRecord(t *testing.T) {
	newDiskMachine(t)
	pad := filepath.Join(os.Getenv("CLAUDE_CODE_TMPDIR"), "claude-"+strconv.Itoa(os.Getuid()), "s", "1", "scratchpad")
	if err := os.MkdirAll(pad, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runQM("disk"); !strings.Contains(out, "scratchpad folders qm has no record of") {
		t.Errorf("out %q", out)
	}
}
