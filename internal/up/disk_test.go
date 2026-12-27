package up

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// Session ids of the scratchpad tests.
const (
	padA = "aaaaaaaa-0000-4000-8000-000000000001"
	padB = "aaaaaaaa-0000-4000-8000-000000000002"
	padC = "aaaaaaaa-0000-4000-8000-000000000003"
)

const day = 24 * time.Hour

// diskWorld is a project at the main checkout of a finishFixture, with a
// scratchWorld, a reviews and a handoff folder of its own.
type diskWorld struct {
	t       *testing.T
	f       *finishFixture
	pads    scratchWorld
	d       Disk
	reviews string
	live    map[string]bool

	mu   sync.Mutex
	runs []string // each command run, without its folder
	read map[string]int
}

func newDiskWorld(t *testing.T) *diskWorld {
	t.Helper()
	w := &diskWorld{t: t, f: newFinishFixture(t), pads: newScratchWorld(t), live: map[string]bool{}, read: map[string]int{}}
	state := realPath(t.TempDir())
	w.reviews = filepath.Join(state, "reviews")
	w.d = Disk{
		Projects: []Project{{ID: "p1", Root: w.f.main, Done: map[string]time.Time{}}},
		Run: func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
			w.mu.Lock()
			w.runs = append(w.runs, bin+" "+strings.Join(args, " "))
			w.mu.Unlock()
			if bin == "git" {
				return ExecRead(ctx, dir, bin, args...)
			}
			return w.f.gh.run(ctx, dir, bin, args...)
		},
		Procs: func(context.Context) ([]ProcCwd, error) { return nil, nil },
		Live:  func() (map[string]bool, error) { return w.live, nil },
		Recorded: func(sid string) (string, error) {
			w.read[sid]++
			return w.pads.recorded[sid], nil
		},
		Sessions: func() (out []string, _ error) {
			for sid := range w.pads.recorded {
				out = append(out, sid)
			}
			slices.Sort(out)
			return out, nil
		},
		ReviewsDir: w.reviews, HandoffDir: filepath.Join(state, "handoff"), Now: time.Now(),
	}
	return w
}

// worker records a worker of project p1 with a scratchpad, each a minute
// later than the one before.
func (w *diskWorld) worker(sid, name string, done bool) (pad string) {
	w.t.Helper()
	w.d.Records = append(w.d.Records, route.Record{Kind: "worker", Name: name, Cwd: w.f.main, UpProject: "p1", ClaudeSession: sid,
		Time: time.Now().Add(time.Duration(len(w.d.Records)) * time.Minute)})
	if done {
		w.d.Projects[0].Done[sid] = time.Now()
	}
	pad = w.pads.pad(name+sid[len(sid)-1:], 1000)
	w.pads.record(sid, pad)
	return pad
}

// review makes a review folder of project id last written age ago.
func (w *diskWorld) review(name, id string, age time.Duration) string {
	w.t.Helper()
	dir := filepath.Join(w.reviews, name)
	job := filepath.Join(dir, "job.json")
	mustWrite(w.t, job, fmt.Sprintf(`{"repo":"/gone/repo","up_project":%q}`, id))
	at := time.Now().Add(-age)
	for _, path := range []string{job, dir} {
		if err := os.Chtimes(path, at, at); err != nil {
			w.t.Fatal(err)
		}
	}
	return dir
}

// plan is the report, and its text with one line per item.
func (w *diskWorld) plan() (groups []DiskGroup, text string) {
	w.t.Helper()
	var b strings.Builder
	w.d.Report(context.Background(), func(g DiskGroup) {
		groups = append(groups, g)
		fmt.Fprintf(&b, "# %s\n", g.Title)
		for _, it := range g.Items {
			fmt.Fprintf(&b, "%s | %s\n", it.Name, it.Why)
		}
		for _, n := range g.Notes {
			fmt.Fprintf(&b, "note %s\n", n)
		}
	})
	return groups, b.String()
}

func (w *diskWorld) want(text string, parts ...string) {
	w.t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			w.t.Errorf("lacks %q:\n%s", p, text)
		}
	}
}

func (w *diskWorld) lacks(text string, parts ...string) {
	w.t.Helper()
	for _, p := range parts {
		if strings.Contains(text, p) {
			w.t.Errorf("has %q:\n%s", p, text)
		}
	}
}

// du is what du -sk says of dir, in KiB.
func du(t *testing.T, dir string) int64 {
	t.Helper()
	out, err := exec.Command("du", "-sk", dir).Output()
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseInt(strings.Fields(string(out))[0], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// kib is a size as du -k counts it.
func kib(size int64) int64 { return (size + 1023) / 1024 }

func item(t *testing.T, groups []DiskGroup, name string) DiskItem {
	t.Helper()
	var found []DiskItem
	for _, g := range groups {
		for _, it := range g.Items {
			if it.Name == name {
				found = append(found, it)
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d items named %s, want one", len(found), name)
	}
	return found[0]
}

func TestDiskNamesTheCommandForADoneWorktree(t *testing.T) {
	w := newDiskWorld(t)
	w.d.FinishRoot = w.f.main
	git := "`git -C " + w.f.main + " worktree remove " + w.f.wt + "` removes it"
	_, text := w.plan()
	w.want(text, "1 extra worktree(s) in 1 repository(ies)", w.f.wt+" | merged and clean (pull request #7", git)

	// A Record names no command: only what qm finish would pick does.
	w.d.Records = []route.Record{{Kind: "worker", Name: "one", UpProject: "p1", ClaudeSession: padA, Cwd: w.f.wt, Time: time.Now()}}
	_, text = w.plan()
	w.want(text, git)
	w.lacks(text, "qm finish")
	one := w.f.worker()
	one.Name = "one"
	w.d.Finish = map[string]Candidate{w.f.wt: one}
	_, text = w.plan()
	w.want(text, w.f.wt+" | merged and clean (pull request #7", "`qm finish one` removes it")
	w.lacks(text, "worktree remove")
}

// qm finish acts in one project: the lines of another one send there.
func TestDiskNamesNoCommandForAnotherProjectsWorktree(t *testing.T) {
	w := newDiskWorld(t)
	other := newFinishFixture(t)
	// Both fixtures make the same commits, and in one second the same ids.
	finishGit(t, other.wt, "commit", "-q", "--allow-empty", "-m", "other")
	other.head = finishGit(t, other.wt, "rev-parse", "HEAD")
	w.f.gh.out[ghFinishList] = strings.Replace(w.f.gh.out[ghFinishList], w.f.head, other.head, 1)
	w.d.All, w.d.FinishRoot = true, w.f.main
	w.d.Projects = append(w.d.Projects, Project{ID: "p2", Root: other.main})
	_, text := w.plan()
	w.want(text, other.wt+" | merged and clean (pull request #7", "`qm disk` in "+other.main+" names the command")
	w.lacks(text, "removes it")

	// The worktree of another project's worker in a repository of both.
	w.d.Projects[1].Root = t.TempDir()
	w.d.Projects[0].Root, w.d.FinishRoot = other.main, other.main
	w.d.Records = []route.Record{{Kind: "worker", Name: "one", UpProject: "p2", ClaudeSession: padA, Cwd: other.wt, Time: time.Now()}}
	w.d.ByVariable = true
	_, text = w.plan()
	w.want(text, "`qm disk` in "+w.d.Projects[1].Root+", without QM_PROJECT_ID, names the command")
	w.lacks(text, "removes it")
}

// git status does not say what became of a file marked assume-unchanged.
func TestDiskNamesNoCommandWithFilesAssumedUnchanged(t *testing.T) {
	w := newDiskWorld(t)
	finishGit(t, w.f.wt, "update-index", "--skip-worktree", "a.txt")
	mustRemove(t, filepath.Join(w.f.wt, "a.txt"))
	_, text := w.plan()
	w.want(text, "merged and clean", "removes it") // as a sparse checkout leaves it
	mustWrite(t, filepath.Join(w.f.wt, "a.txt"), "the only copy")
	_, text = w.plan()
	w.want(text, w.f.wt+" | 1 tracked file(s) marked assume-unchanged or skip-worktree", "pull request #7")
	w.lacks(text, "merged and clean", "removes it")
	finishGit(t, w.f.wt, "update-index", "--no-skip-worktree", "a.txt")
	finishGit(t, w.f.wt, "update-index", "--assume-unchanged", "a.txt")
	mustWrite(t, filepath.Join(w.f.wt, "a.txt"), "the only copy")
	_, text = w.plan()
	w.want(text, w.f.wt+" | 1 tracked file(s) marked", "pull request #7")
	w.lacks(text, "merged and clean", "removes it")
}

// atGh runs do once, before the first gh call.
func (w *diskWorld) atGh(do func()) {
	run, once := w.d.Run, sync.OnceFunc(do)
	w.d.Run = func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
		if bin == "gh" {
			once()
		}
		return run(ctx, dir, bin, args...)
	}
}

// Once the proof has looked for a lock, its answer is the line: a lock that was
// listed before and is gone is not spoken of.
func TestDiskTakesTheLockFromTheProof(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, w *diskWorld)
		want  string
	}{
		"it passes":  {func(*testing.T, *diskWorld) {}, " | merged and clean"},
		"it refuses": {func(t *testing.T, w *diskWorld) { mustWrite(t, filepath.Join(w.f.wt, "new.txt"), "x") }, " | 1 uncommitted or untracked file(s)"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newDiskWorld(t)
			tc.setup(t, w)
			finishGit(t, w.f.main, "worktree", "lock", w.f.wt)
			w.atGh(func() { finishGit(t, w.f.main, "worktree", "unlock", w.f.wt) })
			_, text := w.plan()
			w.want(text, w.f.wt+tc.want)
			w.lacks(text, "it is locked")
		})
	}
}

func TestDiskSaysWhyAWorktreeIsNotDone(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, w *diskWorld)
		want  []string
	}{
		"uncommitted files": {func(t *testing.T, w *diskWorld) { mustWrite(t, filepath.Join(w.f.wt, "new.txt"), "x") },
			[]string{" | 1 uncommitted or untracked file(s)", "pull request #7", "1 commit(s) not on main"}},
		"unmerged commits": {func(_ *testing.T, w *diskWorld) { w.f.gh.out[ghFinishList] = "[]" },
			[]string{" | branch feature-x has no pull request; 1 commit(s) not on main"}},
		"both": {func(t *testing.T, w *diskWorld) {
			w.f.gh.out[ghFinishList] = "[]"
			mustWrite(t, filepath.Join(w.f.wt, "new.txt"), "x")
		}, []string{"has no pull request; 1 uncommitted or untracked file(s); 1 commit(s) not on main"}},
		"an open pull request": {func(_ *testing.T, w *diskWorld) { w.f.gh.out[ghFinishList] = w.f.prJSON("OPEN", w.f.head) },
			[]string{" | pull request #7 of branch feature-x is still open"}},
		"a commit after the merge": {func(t *testing.T, w *diskWorld) { finishGit(t, w.f.wt, "commit", "-q", "--allow-empty", "-m", "more") },
			[]string{" | branch feature-x is at ", "the branch moved"}},
		"a running process": {func(_ *testing.T, w *diskWorld) {
			w.d.Procs = func(context.Context) ([]ProcCwd, error) {
				return []ProcCwd{{PID: 42, Cmd: "node", Cwd: w.f.wt}}, nil
			}
		}, []string{" | it is the current folder of pid 42 (node)"}},
		"processes not read": {func(_ *testing.T, w *diskWorld) {
			w.d.Procs = func(context.Context) ([]ProcCwd, error) { return nil, errors.New("no lsof") }
		}, []string{"the running processes' folders were not read: no lsof"}},
		"a detached commit": {func(t *testing.T, w *diskWorld) { finishGit(t, w.f.wt, "switch", "-q", "--detach") },
			[]string{" | it is on no branch (detached); 1 commit(s) not on main"}},
		"a lock": {func(t *testing.T, w *diskWorld) {
			finishGit(t, w.f.main, "worktree", "lock", "--reason", "on loan", w.f.wt)
		},
			[]string{" | it is locked (git worktree lock): on loan; pull request #"}},
		"a lock and no pull request": {func(t *testing.T, w *diskWorld) {
			w.f.gh.out[ghFinishList] = "[]"
			finishGit(t, w.f.main, "worktree", "lock", "--reason", "on loan", w.f.wt)
		}, []string{"has no pull request", "; it is locked (git worktree lock): on loan\n"}},
		"a lock, and another branch after the pull request was read": {func(t *testing.T, w *diskWorld) {
			finishGit(t, w.f.main, "worktree", "lock", "--reason", "on loan", w.f.wt)
			w.atGh(func() { finishGit(t, w.f.wt, "switch", "-q", "-c", "other") })
		}, []string{" | it is not on branch feature-x now", "; it is locked (git worktree lock): on loan\n"}},
		"a lock and no folder": {func(t *testing.T, w *diskWorld) {
			finishGit(t, w.f.main, "worktree", "lock", w.f.wt)
			w.f.moveWorktreeAway(t)
		}, []string{" | its folder is not there", "it is locked"}},
		"another repository in an ignored folder": {func(t *testing.T, w *diskWorld) {
			mustWrite(t, filepath.Join(w.f.main, ".git", "info", "exclude"), "deps/\n")
			finishGit(t, w.f.wt, "init", "-q", filepath.Join(w.f.wt, "deps", "lib"))
		}, []string{"its ignored folder deps/ holds another repository"}},
		"another project's worktree in an ignored folder": {func(t *testing.T, w *diskWorld) {
			other := newFinishFixture(t)
			mustWrite(t, filepath.Join(w.f.main, ".git", "info", "exclude"), "deps/\n")
			finishGit(t, other.main, "worktree", "add", "-q", "-b", "inner", filepath.Join(w.f.wt, "deps", "lib"))
			w.d.Projects = append(w.d.Projects, Project{ID: "p2", Root: other.main})
			w.f.gh.out["gh pr list --head inner --state all --json "+ghFinishFields+" --limit 20"] = "[]"
			finishGit(t, other.main, "worktree", "remove", other.wt)
		}, []string{"its ignored folder deps/ holds another repository"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newDiskWorld(t)
			tc.setup(t, w)
			_, text := w.plan()
			w.want(text, append(tc.want, w.f.wt+" | ")...)
			w.lacks(text, "merged and clean", "removes it")
		})
	}
}

func TestDiskNamesTheEntriesWhoseFolderIsGone(t *testing.T) {
	w := newDiskWorld(t)
	w.f.moveWorktreeAway(t)
	_, text := w.plan()
	w.want(text, "1 worktree entry(ies) whose folder is gone", w.f.main+": "+w.f.wt+" | `qm clean --yes` prunes them", "0 extra worktree(s)")
}

// git calls an entry prunable too when only the folder's .git file is gone.
func TestDiskMeasuresAPrunableWorktreeThatIsThere(t *testing.T) {
	w := newDiskWorld(t)
	mustWrite(t, filepath.Join(w.f.wt, "big"), strings.Repeat("x", 100_000))
	if err := os.Remove(filepath.Join(w.f.wt, ".git")); err != nil {
		t.Fatal(err)
	}
	groups, text := w.plan()
	w.want(text, "1 extra worktree(s)", w.f.wt+" | git calls it prunable, but its folder is there")
	w.lacks(text, "prunes them")
	if it := item(t, groups, w.f.wt); it.Size < 100_000 || it.Written.IsZero() {
		t.Errorf("measured %+v", it.Usage)
	}
}

func TestDiskSaysTheStateOfARecordedScratchpad(t *testing.T) {
	const finished = "emptied when the worker is finished with `qm up done` or `qm finish`, unless it holds a repository or another session shares it"
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	done, first, last := w.worker(padA, "one", true), w.worker(padB, "two", false), w.worker(padC, "two", false)
	_, text := w.plan()
	w.want(text, "3 recorded scratchpad(s)", done+" | worker one is marked done", first+" | an earlier session of worker two", last+" | worker two: "+finished)
	w.live[padC] = true
	_, text = w.plan()
	w.want(text, last+" | worker two runs: "+finished)
	w.d.Live = func() (map[string]bool, error) { return nil, errors.New("no ps") }
	_, text = w.plan()
	w.want(text, "note the running sessions were not read: no ps")
	w.d.Recorded = func(string) (string, error) { return "", errors.New("a link") }
	_, text = w.plan()
	w.want(text, "scratchpad of session "+padA+" | its record was not read: a link")
}

// A recorded path is walked only when it is a scratchpad, no link in it.
func TestDiskDoesNotWalkWhatIsNoScratchpad(t *testing.T) {
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	w.worker(padA, "one", false)
	w.worker(padB, "two", false)
	w.pads.record(padA, w.f.main)
	linked := filepath.Join(w.pads.root, "s", "linked", "scratchpad")
	w.pads.link(w.f.main, linked)
	w.pads.record(padB, linked)
	groups, text := w.plan()
	w.want(text, w.f.main+" | not measured: its last element is not scratchpad", linked+" | not measured: a folder in its path is a link")
	for _, name := range []string{w.f.main, linked} {
		if it := item(t, groups, name); it.Size != 0 {
			t.Errorf("%s was measured: %+v", name, it)
		}
	}
}

// Each record is read once, and one folder under two spellings is one line,
// in one group.
func TestDiskCountsAFolderOnce(t *testing.T) {
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	alias := filepath.Join(t.TempDir(), "tmp")
	w.pads.link(w.pads.tmp, alias)
	scratchTemps = func() []string { return []string{alias, w.pads.tmp} }
	pad := w.worker(padA, "one", false)
	w.worker(padB, "two", false)
	w.pads.record(padB, strings.Replace(pad, w.pads.tmp, alias, 1))
	free := w.pads.pad("free", 100_000)
	groups, text := w.plan()
	if n := strings.Count(text, "one1/scratchpad | "); n != 1 {
		t.Errorf("%d lines for one folder:\n%s", n, text)
	}
	w.want(text, "worker one: ", "worker two: ")
	item(t, groups, free)
	if all := groupOf(t, groups, "scratchpad folders qm has no record of").Total(); kib(all.Size) != du(t, free)+du(t, filepath.Join(w.pads.root, "s", "two2", "scratchpad")) {
		t.Errorf("no record: %d KiB:\n%s", kib(all.Size), text)
	}
	for sid, n := range w.read {
		if n != 1 {
			t.Errorf("the record of %s was read %d times", sid, n)
		}
	}
}

func groupOf(t *testing.T, groups []DiskGroup, title string) DiskGroup {
	t.Helper()
	for _, g := range groups {
		if strings.Contains(g.Title, title) {
			return g
		}
	}
	t.Fatalf("no group %q", title)
	return DiskGroup{}
}

// A worktree made inside a scratchpad is a line of its own, and not in the
// scratchpad's size as well.
func TestDiskCountsAWorktreeInAScratchpadOnce(t *testing.T) {
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	pad := w.pads.pad("free", 1000)
	in := filepath.Join(pad, "wt")
	finishGit(t, w.f.main, "worktree", "add", "-q", "-b", "inner", in)
	mustWrite(t, filepath.Join(in, "big"), strings.Repeat("x", 3_000_000))
	groups, text := w.plan()
	w.want(text, "note 1 folder(s) inside them have a line of their own, and count there")
	it, all := item(t, groups, in), groupOf(t, groups, "no record of").Total()
	if it.Size < 3_000_000 || all.Size >= 3_000_000 || kib(it.Size)+kib(all.Size) != du(t, pad) {
		t.Errorf("the worktree %d, the scratchpads %d, du %d KiB", it.Size, all.Size, du(t, pad))
	}
}

// A folder that is a worktree and a scratchpad is one line, the worktree's.
func TestDiskCountsAWorktreeThatIsAScratchpadOnce(t *testing.T) {
	for name, record := range map[string]bool{"recorded": true, "not recorded": false} {
		t.Run(name, func(t *testing.T) {
			w := newDiskWorld(t)
			w.f.gh.out[ghFinishList] = "[]"
			pad := filepath.Join(w.pads.root, "s", "both", "scratchpad")
			w.pads.mkdir(filepath.Dir(pad))
			finishGit(t, w.f.main, "worktree", "add", "-q", "-b", "inner", pad)
			if record {
				w.d.Records = []route.Record{{Kind: "worker", Name: "one", Cwd: w.f.main, UpProject: "p1", ClaudeSession: padA, Time: time.Now()}}
				w.pads.record(padA, pad)
			}
			groups, text := w.plan()
			w.want(text, "2 extra worktree(s)", "0 recorded scratchpad(s)")
			if it := item(t, groups, pad); kib(it.Size) != du(t, pad) {
				t.Errorf("%d KiB, du %d", kib(it.Size), du(t, pad))
			}
		})
	}
}

// What has no line in this report stays in the size of the folder it is in.
func TestDiskLeavesWhatItDoesNotShowInTheFolderItIsIn(t *testing.T) {
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	scratchTemps = func() []string { return []string{w.f.wt} }
	pad := filepath.Join(w.f.wt, filepath.Base(w.pads.root), "s", "x", "scratchpad")
	w.pads.write(filepath.Join(pad, "big"), 3_000_000)
	w.pads.record(padA, pad)
	groups, text := w.plan()
	w.lacks(text, pad)
	if it := item(t, groups, w.f.wt); kib(it.Size) != du(t, w.f.wt) {
		t.Errorf("%d KiB, du %d:\n%s", kib(it.Size), du(t, w.f.wt), text)
	}
	// With All it has one, and counts there.
	w.d.All = true
	groups, _ = w.plan()
	if wt, in := item(t, groups, w.f.wt), item(t, groups, pad); in.Size < 3_000_000 || kib(wt.Size)+kib(in.Size) != du(t, w.f.wt) {
		t.Errorf("%d and %d KiB, du %d", kib(wt.Size), kib(in.Size), du(t, w.f.wt))
	}
}

func TestDiskSumsTheScratchpadsWithNoRecord(t *testing.T) {
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	w.worker(padA, "one", false)
	var pads []string
	var want int64
	for i := range 7 {
		pad := w.pads.pad(fmt.Sprintf("n%d", i), 100_000*(i+1))
		pads = append(pads, pad)
		want += du(t, pad)
	}
	w.pads.link(filepath.Dir(pads[0]), filepath.Join(w.pads.root, "s", "link"))
	groups, text := w.plan()
	w.want(text, "7 folder(s), the largest below | ", "cleanupPeriodDays", pads[6]+" | ", pads[2]+" | ")
	w.lacks(text, pads[1]+" | ")
	if g := groupOf(t, groups, "no record of"); len(g.Items) != 6 || kib(g.Total().Size) != want {
		t.Errorf("%d items, %d KiB, want %d:\n%s", len(g.Items), kib(g.Total().Size), want, text)
	}
}

func TestDiskCountsTheReviewFolders(t *testing.T) {
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	w.review("20261001-101010-aaaaaa", "p1", 40*day)
	w.review("20261101-101010-bbbbbb", "p1", 20*day)
	w.review("20261001-101010-cccccc", "p2", 40*day)
	w.review("notes", "p1", 40*day)
	if err := os.Symlink(t.TempDir(), filepath.Join(w.reviews, "20261001-101010-dddddd")); err != nil {
		t.Fatal(err)
	}
	groups, text := w.plan()
	w.want(text, "2 folder(s) | ", "1 of them last written more than 30 days ago | ", "note 1 more are of other projects")
	if g := groupOf(t, groups, "review folders"); g.Total().Size != g.Items[0].Size {
		t.Errorf("the older ones count twice: %+v", g)
	}
	w.d.All = true
	_, text = w.plan()
	w.want(text, "3 folder(s) | ", "2 of them last written more than 30 days ago | ", "note 2 other entries of "+w.reviews+" are no review folders")
}

// A review with no project recorded is tied by its repository, a worktree
// that is gone included.
func TestDiskTiesAReviewByItsRepository(t *testing.T) {
	w := newDiskWorld(t)
	dir := w.review("20250101-101010-aaaaaa", "", 400*day)
	mustWrite(t, filepath.Join(dir, "job.json"), fmt.Sprintf(`{"repo":%q}`, filepath.Join(w.f.main, ".claude", "worktrees", "gone")))
	_, text := w.plan()
	w.want(text, "1 folder(s) | ")
}

// What is no regular file of a sane size is not read, and never waited for.
func TestDiskDoesNotReadAJobFileThatIsNone(t *testing.T) {
	for name, put := range map[string]func(t *testing.T, w *diskWorld, job string) error{
		"a FIFO": func(_ *testing.T, _ *diskWorld, job string) error { return syscall.Mkfifo(job, 0o600) },
		"a link": func(t *testing.T, w *diskWorld, job string) error {
			mustWrite(t, filepath.Join(w.reviews, "other.json"), `{"up_project":"p1"}`)
			return os.Symlink("../other.json", job)
		},
		"too large": func(_ *testing.T, _ *diskWorld, job string) error {
			return os.WriteFile(job, append([]byte(`{"up_project":"p1"}`), bytes.Repeat([]byte(" "), maxJobFile)...), 0o600)
		},
		"no JSON": func(_ *testing.T, _ *diskWorld, job string) error { return os.WriteFile(job, []byte("{"), 0o600) },
		"none":    func(*testing.T, *diskWorld, string) error { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			w := newDiskWorld(t)
			w.f.gh.out[ghFinishList] = "[]"
			job := filepath.Join(w.review("20261001-101010-aaaaaa", "p1", day), "job.json")
			if err := os.Remove(job); err != nil {
				t.Fatal(err)
			}
			if err := put(t, w, job); err != nil {
				t.Fatal(err)
			}
			said := make(chan string, 1)
			go func() { _, text := w.plan(); said <- text }()
			select {
			case text := <-said:
				w.want(text, "note 1 more have a job.json that was not read")
				w.lacks(text, "1 folder(s) | ")
			case <-time.After(20 * time.Second):
				t.Fatal("it waits for the job file")
			}
		})
	}
}

func TestDiskShowsTheHandoffNotes(t *testing.T) {
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	own, other := filepath.Join(w.d.HandoffDir, "p1"), filepath.Join(w.d.HandoffDir, "p2")
	mustWrite(t, filepath.Join(own, "one.md"), "note")
	mustWrite(t, filepath.Join(other, "two.md"), "other")
	mustWrite(t, filepath.Join(w.d.HandoffDir, "loose.md"), "loose!")
	groups, text := w.plan()
	w.lacks(text, other, "of no project | ")
	if it := item(t, groups, own); kib(it.Size) != du(t, own) {
		t.Errorf("%d KiB, du %d", kib(it.Size), du(t, own))
	}
	w.d.All = true
	_, text = w.plan()
	w.want(text, own+" | ", other+" | ", "1 file(s) in "+w.d.HandoffDir+", of no project | ")
}

// The repositories of the workers' folders are looked at too, each once, and
// only those a recorded folder that is there lies in.
func TestDiskLooksAtTheWorkersRepositories(t *testing.T) {
	w := newDiskWorld(t)
	other := newFinishFixture(t)
	w.f.gh.out[ghFinishList] = "[]"
	w.d.Records = []route.Record{
		{Kind: "worker", UpProject: "p1", ClaudeSession: padA, Cwd: other.wt},
		{Kind: "worker", UpProject: "p1", ClaudeSession: padB, Cwd: other.main},
	}
	_, text := w.plan()
	w.want(text, "2 extra worktree(s) in 2 repository(ies)", w.f.wt+" | ", other.wt+" | ")
	for name, r := range map[string]route.Record{
		"another project's":        {UpProject: "p2", Cwd: other.main},
		"its folders are gone":     {UpProject: "p1", Cwd: "/gone/x", Worktree: "/gone/y", Project: other.main},
		"its gone folder was here": {UpProject: "p1", Cwd: filepath.Join(other.main, "gone"), Project: other.main},
	} {
		r.Kind, r.ClaudeSession = "worker", padA
		w.d.Records = []route.Record{r}
		_, text = w.plan()
		if !strings.Contains(text, "1 extra worktree(s) in 1 repository(ies)") || strings.Contains(text, other.wt) {
			t.Errorf("%s:\n%s", name, text)
		}
	}
}

// A folder is of a repository only when the repository lists it: a copy of a
// worktree names one that does not know it.
func TestDiskLooksOnlyAtRepositoriesThatListTheFolder(t *testing.T) {
	w := newDiskWorld(t)
	other := newFinishFixture(t)
	w.f.gh.out[ghFinishList] = "[]"
	clone := filepath.Join(t.TempDir(), "copy")
	if err := os.CopyFS(clone, os.DirFS(other.wt)); err != nil {
		t.Fatal(err)
	}
	below := filepath.Join(other.wt, "below")
	w.pads.mkdir(below)
	for name, tc := range map[string]struct {
		r    route.Record
		want bool
	}{
		"a copy as the worker's folder": {route.Record{Cwd: clone}, false},
		"a copy as its worktree":        {route.Record{Worktree: clone}, false},
		"a folder in a worktree":        {route.Record{Cwd: below}, true},
		"a worktree that is a folder":   {route.Record{Worktree: below}, false},
		"a worktree":                    {route.Record{Worktree: other.wt}, true},
	} {
		tc.r.Kind, tc.r.UpProject, tc.r.ClaudeSession = "worker", "p1", padA
		w.d.Records = []route.Record{tc.r}
		_, text := w.plan()
		if got := strings.Contains(text, other.wt+" | "); got != tc.want {
			t.Errorf("%s: looked at %v:\n%s", name, got, text)
		}
	}
}

func TestDiskListsARepositoryOnce(t *testing.T) {
	w := newDiskWorld(t)
	finishGit(t, w.f.main, "worktree", "add", "-q", "-b", "inner", w.f.wt+"2")
	w.d.Records = []route.Record{{Kind: "worker", UpProject: "p1", ClaudeSession: padA, Cwd: w.f.wt}, {Kind: "worker", UpProject: "p1", ClaudeSession: padB, Cwd: w.f.wt + "2"}}
	finishGit(t, w.f.wt, "switch", "-q", "--detach") // no proof, which lists them too
	finishGit(t, w.f.wt+"2", "switch", "-q", "--detach")
	w.plan()
	n := 0
	for _, r := range w.runs {
		if strings.HasPrefix(r, "git worktree list") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("listed %d times: %q", n, w.runs)
	}
}

// Of a project whose folder is gone nothing is said as of one that is there.
func TestDiskReportsAProjectWhoseFolderIsGone(t *testing.T) {
	w := newDiskWorld(t)
	other := newFinishFixture(t)
	w.f.gh.out[ghFinishList] = "[]"
	w.d.All = true
	root := filepath.Join(t.TempDir(), "moved")
	w.d.Projects = append(w.d.Projects, Project{ID: "p2", Root: root, Done: map[string]time.Time{padA: time.Now()}})
	pad := w.pads.pad("old", 1000)
	w.pads.record(padA, pad)
	w.d.Records = []route.Record{{Kind: "worker", Name: "old", UpProject: "p2", ClaudeSession: padA, Cwd: other.wt}}
	_, text := w.plan()
	w.want(text, "1 project(s) whose folder is gone", root+" | ", "1 extra worktree(s) in 1 repository(ies)",
		pad+" | session "+padA+" of project p2, whose folder is gone")
	w.lacks(text, other.wt, "worker old")
	for i := range 6 {
		w.d.Projects = append(w.d.Projects, Project{ID: fmt.Sprintf("q%d", i), Root: filepath.Join(root, strconv.Itoa(i))})
	}
	_, text = w.plan()
	w.want(text, "7 project(s) whose folder is gone", filepath.Join(root, "3")+" | ", "note and 2 more")
	w.lacks(text, filepath.Join(root, "4"))
}

// readsOnly are the starts of the commands that write nothing.
var readsOnly = []string{"git worktree list ", "git rev-parse ", "git rev-list ", "git symbolic-ref --quiet --short HEAD", "git symbolic-ref --short refs/remotes/origin/HEAD",
	"git --no-optional-locks status ", "git status ", "git ls-files -v -z", "git symbolic-ref --quiet refs/heads/feature-x", "git for-each-ref --contains ", "git --git-dir=", "gh pr list "}

func TestDiskRunsOnlyCommandsThatRead(t *testing.T) {
	w := newDiskWorld(t)
	w.plan()
	w.f.gh.out[ghFinishList] = "[]"
	w.plan()
	w.f.moveWorktreeAway(t)
	w.plan()
	// An entry on no branch is asked about too.
	detached := w.f.wt + "-2"
	finishGit(t, w.f.main, "worktree", "add", "-q", "--detach", detached)
	if err := os.RemoveAll(detached); err != nil {
		t.Fatal(err)
	}
	w.plan()
	if len(w.runs) == 0 {
		t.Fatal("nothing ran")
	}
	for _, r := range w.runs {
		if !slices.ContainsFunc(readsOnly, func(p string) bool { return strings.HasPrefix(r, p) }) {
			t.Errorf("ran %q", r)
		}
	}
}

func TestDiskStartsNoFilesystemMonitor(t *testing.T) {
	w := newDiskWorld(t)
	w.f.gh.out[ghFinishList] = "[]"
	hook, ran := filepath.Join(t.TempDir(), "monitor"), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+ran+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	finishGit(t, w.f.main, "config", "core.fsmonitor", hook)
	_, text := w.plan()
	w.want(text, "1 commit(s) not on main")
	if exists(t, ran) {
		t.Error("git ran the filesystem monitor")
	}
	if finishGit(t, w.f.wt, "status"); !exists(t, ran) {
		t.Error("the monitor never runs: the test shows nothing")
	}
}

// A partial clone would fetch the objects a check needs.
func TestDiskFetchesNothingIntoAPartialClone(t *testing.T) {
	w := newDiskWorld(t)
	finishGit(t, w.f.origin, "config", "uploadpack.allowFilter", "true")
	finishGit(t, w.f.origin, "config", "uploadpack.allowAnySHA1InWant", "true")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clone, wt := filepath.Join(base, "clone"), filepath.Join(base, "wt")
	finishGit(t, base, "clone", "-q", "--filter=tree:0", "file://"+w.f.origin, clone)
	finishGit(t, clone, "worktree", "add", "-q", "-b", "feature-x", wt, "main")
	// The branch's commit is here, its tree is not.
	finishGit(t, clone, "update-ref", "refs/heads/feature-x", w.f.head)
	w.d.Projects[0].Root = clone
	w.f.gh.out[ghFinishList] = "[]"
	count := func() string { return finishGit(t, clone, "count-objects", "-v") }
	before := count()
	_, text := w.plan()
	w.want(text, wt+" | ", "its status was not read")
	if after := count(); after != before {
		t.Errorf("objects were fetched:\n%s\n%s", before, after)
	}
	if finishGit(t, wt, "status"); count() == before {
		t.Error("git fetches nothing here: the test shows nothing")
	}
}

func TestMeasureIsWhatDuSays(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a", "f"), strings.Repeat("x", 300_000))
	mustWrite(t, filepath.Join(dir, "b", "small"), "123")
	for i := range 40 {
		mustWrite(t, filepath.Join(dir, "many", strconv.Itoa(i)), "x")
	}
	if err := os.Link(filepath.Join(dir, "a", "f"), filepath.Join(dir, "b", "again")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(dir, "a", "root")); err != nil {
		t.Fatal(err)
	}
	sparse, err := os.Create(filepath.Join(dir, "sparse"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(sparse.Truncate(50_000_000), sparse.Sync(), sparse.Close()); err != nil {
		t.Fatal(err)
	}
	u := measure(dir, nil).Usage
	if want := du(t, dir); kib(u.Size) != want || u.Partial || time.Since(u.Written) > time.Minute {
		t.Errorf("measure = %+v (%d KiB), du %d KiB", u, kib(u.Size), want)
	}
	b := filepath.Join(realPath(dir), "b")
	without := measure(dir, map[string]bool{b: true, realPath(dir): true})
	if want := du(t, dir) - du(t, filepath.Join(dir, "b")) + 300; without.skipped != 1 || without.Size >= u.Size || kib(without.Size) > want {
		t.Errorf("without b = %+v", without)
	}
	if u := measure(filepath.Join(dir, "none"), nil); !u.Partial {
		t.Errorf("a missing folder = %+v", u)
	}
}

// The scratchpad cleanup says the same size.
func TestScratchSizeIsWhatDuSays(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 300_000)
	if err := os.Link(filepath.Join(a, "out", "build.bin"), filepath.Join(a, "again")); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(a, "again"), 60_000_000); err != nil {
		t.Fatal(err)
	}
	w.record("s1", a)
	size := sizeAbout(du(t, a)*1024, true)
	if got := w.remove(Scratch{DryRun: true}, "s1"); !strings.Contains(got, ", "+size+", ") {
		t.Errorf("lines = %q, want %s", got, size)
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// The line printer shows a tab as a space, so a command with the one path
// would read as the command for the other.
func TestDiskNamesNoCommandForAPathShownAsAnother(t *testing.T) {
	w := newDiskWorld(t)
	base := realPath(t.TempDir())
	space, tab := filepath.Join(base, "x y"), filepath.Join(base, "x\ty")
	finishGit(t, w.f.main, "worktree", "move", w.f.wt, space)
	_, text := w.plan()
	w.want(text, "worktree remove '"+space+"'` removes it")
	finishGit(t, w.f.main, "worktree", "move", space, tab)
	finishGit(t, w.f.main, "worktree", "add", "-q", "--detach", space)
	_, text = w.plan()
	w.want(text, "merged and clean", "the path has characters that cannot be shown safely")
	w.lacks(text, "removes it")
}

func TestDiskCountsAHandoffLinkAsTheLink(t *testing.T) {
	for name, all := range map[string]bool{"one project": false, "all": true} {
		t.Run(name, func(t *testing.T) {
			w := newDiskWorld(t)
			w.d.All = all
			target := t.TempDir()
			mustWrite(t, filepath.Join(target, "big"), strings.Repeat("x", 1<<20))
			mustWrite(t, filepath.Join(w.d.HandoffDir, "other", "note.md"), "n")
			link := filepath.Join(w.d.HandoffDir, "p1")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			groups, text := w.plan()
			w.want(text, "p1 | handoff notes and briefs; qm removes none; a link, not followed")
			for _, g := range groups {
				if g.Title == "handoff notes" && g.Total().Size >= 1<<20 {
					t.Errorf("the link was followed: %v", g.Total())
				}
			}
		})
	}
}

// The entries are git's to prune, and qm clean --yes runs that, unless the
// prune could lose something (issue 239).
func TestDiskSaysWhyTheEntriesStay(t *testing.T) {
	// gone makes a worktree beside f's, and removes its folder.
	gone := func(t *testing.T, f *finishFixture, do func(dir string), args ...string) {
		dir := f.wt + "-2"
		finishGit(t, f.main, append(append([]string{"worktree", "add", "-q"}, args...), dir)...)
		if do != nil {
			do(dir)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(t *testing.T) func(string) {
		return func(dir string) { finishGit(t, dir, "commit", "-q", "--allow-empty", "-m", "only here") }
	}
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, f *finishFixture)
		why  []string
	}{
		{"on a branch", func(t *testing.T, f *finishFixture) { gone(t, f, nil, "-b", "b2") }, nil},
		{"on no branch, its head on a branch", func(t *testing.T, f *finishFixture) { gone(t, f, nil, "--detach") }, nil},
		{"on no branch, its head under a tag only", func(t *testing.T, f *finishFixture) {
			gone(t, f, func(dir string) {
				commit(t)(dir)
				finishGit(t, dir, "tag", "-a", "-m", "kept", "kept")
			}, "--detach")
		}, nil},
		{"on no branch, its head on a remote branch only", func(t *testing.T, f *finishFixture) {
			gone(t, f, func(dir string) {
				commit(t)(dir)
				finishGit(t, dir, "update-ref", "refs/remotes/origin/kept", "HEAD")
			}, "--detach")
		}, nil},
		{"on no branch, its head nowhere", func(t *testing.T, f *finishFixture) { gone(t, f, commit(t), "--detach") },
			[]string{"-2 was at ", "on no branch", "no branch, remote branch or tag contains"}},
		{"a submodule repository in its admin folder", func(t *testing.T, f *finishFixture) {
			lib := filepath.Join(t.TempDir(), "lib")
			finishGit(t, f.main, "init", "-q", "-b", "main", lib)
			finishGit(t, lib, "commit", "-q", "--allow-empty", "-m", "lib")
			allow := []string{"-c", "protocol.file.allow=always", "submodule"}
			finishGit(t, f.main, append(allow, "add", "-q", lib, "lib")...)
			finishGit(t, f.main, "commit", "-q", "-m", "submodule")
			gone(t, f, func(dir string) { finishGit(t, dir, append(allow, "update", "-q", "--init")...) }, "-b", "b2")
		}, []string{"-2 holds submodule repositories", "a prune would delete", filepath.Join("worktrees", "wt-2", "modules")}},
		{"staged changes", func(t *testing.T, f *finishFixture) {
			gone(t, f, func(dir string) {
				mustWrite(t, filepath.Join(dir, "new"), "only staged\n")
				finishGit(t, dir, "add", "new")
			}, "-b", "b2")
		}, []string{"-2 has staged changes", "a prune would delete the index"}},
		// The index is the commit's again; what was staged is in the autostash,
		// which only the folder in git names.
		{"a stopped rebase with an autostash", func(t *testing.T, f *finishFixture) {
			gone(t, f, func(dir string) {
				commit(t)(dir)
				mustWrite(t, filepath.Join(dir, "new"), "only staged\n")
				finishGit(t, dir, "add", "new")
				finishGit(t, dir, "-c", "sequence.editor=echo break >", "rebase", "-q", "-i", "--autostash", "HEAD~1")
				if staged := finishGit(t, dir, "status", "--porcelain"); staged != "" {
					t.Fatalf("still staged: %s", staged)
				}
			}, "-b", "b2")
		}, []string{"-2 holds a rebase in progress", "a prune would delete"}},
		// The merge changes no file, so only MERGE_HEAD tells of it.
		{"a stopped merge of a commit on no branch", func(t *testing.T, f *finishFixture) {
			gone(t, f, func(dir string) {
				commit(t)(dir)
				tip := finishGit(t, dir, "rev-parse", "HEAD")
				finishGit(t, dir, "reset", "-q", "--hard", "HEAD~1")
				finishGit(t, dir, "merge", "-q", "--no-ff", "--no-commit", tip)
			}, "-b", "b2")
		}, []string{"-2 holds a merge in progress", "a prune would delete"}},
		{"a ref of the worktree's own", func(t *testing.T, f *finishFixture) {
			gone(t, f, func(dir string) {
				commit(t)(dir)
				finishGit(t, dir, "update-ref", "refs/worktree/keep", "HEAD")
				finishGit(t, dir, "reset", "-q", "--hard", "HEAD~1")
			}, "-b", "b2")
		}, []string{"-2 has refs of its own", "refs/worktree/keep"}},
		{"a folder git keeps and does not list", func(t *testing.T, f *finishFixture) {
			gone(t, f, nil, "-b", "b2")
			mustWrite(t, filepath.Join(f.main, ".git", "worktrees", "unlisted", "HEAD"), "ref: refs/heads/main\n")
		}, []string{"unlisted", "does not list it"}},
		{"two folders git keeps for one worktree", func(t *testing.T, f *finishFixture) {
			gone(t, f, nil, "-b", "b2")
			mustWrite(t, filepath.Join(f.main, ".git", "worktrees", "twin", "gitdir"), filepath.Join(f.wt, ".git")+"\n")
			mustWrite(t, filepath.Join(f.main, ".git", "worktrees", "twin", "HEAD"), "ref: refs/heads/main\n")
		}, []string{"keeps two folders for ", "a prune would delete one"}},
		{"a prunable entry whose folder is there", func(t *testing.T, f *finishFixture) {
			gone(t, f, nil, "-b", "b2")
			if err := os.Remove(filepath.Join(f.wt, ".git")); err != nil {
				t.Fatal(err)
			}
		}, []string{"would forget ", " too, whose folder is there"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newDiskWorld(t)
			tc.set(t, w.f)
			before := finishGit(t, w.f.main, "worktree", "list", "--porcelain")
			groups, _ := w.plan()
			items := groupOf(t, groups, "1 worktree entry(ies) whose folder is gone").Items
			if len(items) != 1 {
				t.Fatalf("items %+v", items)
			}
			if tc.why == nil {
				if items[0].Why != "`qm clean --yes` prunes them" {
					t.Errorf("why %q", items[0].Why)
				}
			} else {
				w.want(items[0].Why, tc.why...)
				w.lacks(items[0].Why, "qm clean")
			}
			if after := finishGit(t, w.f.main, "worktree", "list", "--porcelain"); after != before {
				t.Errorf("the worktrees changed:\n%s\n%s", before, after)
			}
		})
	}
}

func TestDiskNamesCleanAllForAnotherProjectsEntries(t *testing.T) {
	w := newDiskWorld(t)
	w.f.moveWorktreeAway(t)
	w.d.All = true
	_, text := w.plan()
	w.want(text, "`qm clean --all --yes` prunes them")
}

// A disk that is only disconnected leaves an entry that looks gone.
func TestOnRemovable(t *testing.T) {
	for path, want := range map[string]bool{
		"/Volumes/disk/wt": true, "/media/u/disk/wt": true, "/mnt/disk/wt": true, "/run/media/u/disk/wt": true,
		"/srv/wt": false, "/var/mnt/wt": false, "/srv/Volumes/wt": false, "/Volumes-old/wt": false,
		"/mediacenter/wt": false, "/run/user/1/wt": false, "/private/var/folders/x/wt": false,
	} {
		if got := onRemovable(path); got != want {
			t.Errorf("onRemovable(%q) = %v", path, got)
		}
	}
}

// One entry that could be lost leaves all of its repository's: git prunes them
// at once.
func TestPruneOfLeavesARemovableDisksEntry(t *testing.T) {
	run := func(context.Context, string, string, ...string) ([]byte, error) {
		return nil, errors.New("nothing is asked about an entry on a branch")
	}
	wts := []worktree{{Path: "/r", Branch: "refs/heads/main"},
		{Path: "/Volumes/qm-test-no-such-disk/wt", Branch: "refs/heads/b", Prunable: true},
		{Path: filepath.Join(t.TempDir(), "gone"), Branch: "refs/heads/a", Prunable: true}}
	p := pruneOf(context.Background(), run, wts)
	if len(p.Entries) != 2 || !strings.Contains(p.Why, "/Volumes/qm-test-no-such-disk/wt is where removable disks are mounted") {
		t.Errorf("%+v", p)
	}
}

// A head that was not looked up counts as one nothing contains.
func TestPruneOfTakesAFailedLookAsNotContained(t *testing.T) {
	run := func(context.Context, string, string, ...string) ([]byte, error) {
		return []byte("refs/heads/main\n"), errors.New("no")
	}
	wts := []worktree{{Path: "/r", Branch: "refs/heads/main"},
		{Path: filepath.Join(t.TempDir(), "gone"), Head: strings.Repeat("a", 40), Prunable: true}}
	if p := pruneOf(context.Background(), run, wts); !strings.Contains(p.Why, "no branch, remote branch or tag contains") {
		t.Errorf("%+v", p)
	}
}

// The prune deletes an entry's admin folder with what it holds, so an admin
// folder that was not found and read leaves the entries.
func TestPruneOfReadsTheAdminFolder(t *testing.T) {
	dir := realPath(t.TempDir())
	gone := filepath.Join(dir, "gone")
	wts := []worktree{{Path: "/r", Branch: "refs/heads/main"}, {Path: gone, Branch: "refs/heads/a", Prunable: true}}
	relative, err := filepath.Rel(filepath.Join(dir, "worktrees", "x"), filepath.Join(gone, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, gitdir, modules string
		common, index         error
		why, file             string
	}{
		{name: "no submodule", gitdir: filepath.Join(gone, ".git")},
		{name: "a relative path", gitdir: relative, modules: "folder", why: " holds submodule repositories"},
		{name: "a modules folder", gitdir: filepath.Join(gone, ".git"), modules: "folder", why: " holds submodule repositories"},
		{name: "a stopped cherry-pick", gitdir: filepath.Join(gone, ".git"), file: "CHERRY_PICK_HEAD", why: " holds a cherry-pick in progress"},
		{name: "no admin folder names it", gitdir: "/elsewhere/.git", why: "was not read"},
		{name: "no gitdir file", why: "was not read"},
		{name: "an index that was not compared", gitdir: filepath.Join(gone, ".git"), index: errors.New("no"), why: "was not compared with its commit"},
		{name: "git names no common folder", gitdir: filepath.Join(gone, ".git"), common: errors.New("no"), why: "was not read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common := t.TempDir()
			// As deep as dir's, so that the relative path fits.
			admin := filepath.Join(dir, "worktrees", "x")
			if tc.gitdir != relative {
				admin = filepath.Join(common, "worktrees", "x")
			} else {
				common = dir
			}
			if err := os.MkdirAll(admin, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.gitdir != "" {
				mustWrite(t, filepath.Join(admin, "gitdir"), tc.gitdir+"\n")
			}
			if tc.file != "" {
				mustWrite(t, filepath.Join(admin, tc.file), "0\n")
			}
			if tc.modules != "" {
				mustWrite(t, filepath.Join(admin, "modules", "lib", "HEAD"), "ref: refs/heads/main\n")
			}
			run := func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
				if args[0] != "rev-parse" && !strings.HasPrefix(args[0], "--git-dir=") {
					t.Errorf("ran git %v", args)
				}
				if len(args) > 1 && args[1] == "diff-index" {
					return nil, tc.index
				}
				if args[0] != "rev-parse" {
					return nil, nil
				}
				return []byte(common + "\n"), tc.common
			}
			p := pruneOf(context.Background(), run, wts)
			if (tc.why == "") != (p.Why == "") || !strings.Contains(p.Why, tc.why) {
				t.Errorf("why %q, want %q", p.Why, tc.why)
			}
		})
	}
}
