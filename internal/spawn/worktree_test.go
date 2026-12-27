package spawn

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

func gitSays(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir, msg string) {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

// cloned is a repository whose origin's main is one commit ahead of what it
// has fetched: main is its folder, newest that commit.
func cloned(t *testing.T) (main, newest string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	origin, other := filepath.Join(base, "origin.git"), filepath.Join(base, "other")
	main = filepath.Join(base, "main")
	git(t, base, "init", "-q", "--bare", "-b", "main", origin)
	git(t, base, "init", "-q", "-b", "main", other)
	writeFile(t, filepath.Join(other, ".gitignore"), ".claude/\n.env\n*.local\nnode_modules/\nsecrets/\n")
	writeFile(t, filepath.Join(other, "src", "a.txt"), "a\n")
	commit(t, other, "init")
	git(t, other, "remote", "add", "origin", origin)
	git(t, other, "push", "-q", "origin", "main")
	git(t, base, "clone", "-q", origin, main)
	commit(t, other, "newer")
	git(t, other, "push", "-q", "origin", "main")
	return main, gitSays(t, other, "rev-parse", "HEAD")
}

func worktreeRequest(t *testing.T, repo, name string) WorkerRequest {
	t.Helper()
	req := request(t, repo, "fix")
	req.Worktree = name
	return req
}

func TestWorktreeIsMadeOnTheFetchedDefaultBranch(t *testing.T) {
	hermetic(t)
	main, newest := cloned(t)
	l := &fakeLauncher{}
	req := worktreeRequest(t, filepath.Join(main, "src"), "fix-a")
	res, err := Worker(context.Background(), req, testDeps(l))
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	if got := gitSays(t, wt, "rev-parse", "HEAD"); got != newest {
		t.Errorf("worktree head = %s, want the fetched %s", got, newest)
	}
	if got := gitSays(t, wt, "branch", "--show-current"); got != "fix-a" {
		t.Errorf("worktree branch = %q, want fix-a", got)
	}
	if len(l.specs) != 1 || l.specs[0].Cwd != wt || !strings.Contains(res.Script, "cd "+launch.Quote(wt)+" || exit 1") {
		t.Errorf("launched in %+v, script:\n%s\nwant the worktree %s", l.specs, res.Script, wt)
	}
	recs := records(t)
	if len(recs) != 1 {
		t.Fatalf("records = %+v, want one", recs)
	}
	r := recs[0]
	if r.Worktree != wt || r.WorktreeBranch != "fix-a" || r.Cwd != wt || r.Project != wt || r.Branch != "fix-a" {
		t.Errorf("record = %+v, want worktree %s on fix-a", r, wt)
	}
	if res.Worktree == nil || res.Worktree.Path != wt || res.Worktree.Base != "origin/main" {
		t.Errorf("result worktree = %+v", res.Worktree)
	}
}

func TestWorktreeTakesBranchAndBase(t *testing.T) {
	hermetic(t)
	main, newest := cloned(t)
	old := gitSays(t, main, "rev-parse", "HEAD")
	req := worktreeRequest(t, main, "fix-a")
	req.Branch, req.Base = "feature/a", old
	if old == newest {
		t.Fatal("the fixture has nothing to fetch")
	}
	if _, err := Worker(context.Background(), req, testDeps(&fakeLauncher{})); err != nil {
		t.Fatalf("Worker: %v", err)
	}
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	if got := gitSays(t, wt, "rev-parse", "HEAD"); got != old {
		t.Errorf("head = %s, want the base %s", got, old)
	}
	if got := gitSays(t, wt, "branch", "--show-current"); got != "feature/a" {
		t.Errorf("branch = %q, want feature/a", got)
	}
}

func TestWorktreeRefusals(t *testing.T) {
	cases := []struct {
		name string
		set  func(t *testing.T, main string, req *WorkerRequest)
		want string
	}{
		{"the folder exists", func(t *testing.T, main string, _ *WorkerRequest) {
			mkdir(t, filepath.Join(main, ".claude", "worktrees", "fix-a"))
		}, "exists already"},
		{"the branch exists", func(t *testing.T, main string, _ *WorkerRequest) {
			git(t, main, "branch", "fix-a")
		}, "branch fix-a exists already"},
		{"the branch exists on origin", func(t *testing.T, _ string, req *WorkerRequest) {
			other := filepath.Join(filepath.Dir(req.Cwd), "other")
			git(t, other, "push", "-q", "origin", "main:fix-a")
		}, "origin has a branch fix-a"},
		{"a name that leaves the folder", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Worktree = "../fix-a"
		}, "worktree name"},
		{"a branch name git refuses", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Branch = "a..b"
		}, "branch name"},
		{"the branch HEAD", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Branch = "HEAD"
		}, "branch name"},
		{"a branch qm finish refuses", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Branch = "@"
		}, "branch name"},
		{"the branch before", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Branch = "@{-1}"
		}, "branch name"},
		{"a branch name that is not UTF-8", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Branch = "a\xff"
		}, "branch name"},
		{"a base that is no commit", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Base = "nope"
		}, "base nope"},
		{"a base without a worktree", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Worktree, req.Base = "", "main"
		}, "--worktree"},
		{"a branch without a worktree", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Worktree, req.Branch = "", "b"
		}, "--worktree"},
		{"a review session", func(_ *testing.T, _ string, req *WorkerRequest) {
			req.Type = "review"
		}, "review"},
		{"a folder outside git", func(t *testing.T, _ string, req *WorkerRequest) {
			req.Cwd = t.TempDir()
		}, "git repository"},
		{"no origin and no base", func(t *testing.T, main string, _ *WorkerRequest) {
			git(t, main, "remote", "remove", "origin")
		}, "--base"},
		{"an origin that does not answer", func(t *testing.T, main string, _ *WorkerRequest) {
			git(t, main, "remote", "set-url", "origin", filepath.Join(main, "gone.git"))
		}, "git ls-remote"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hermetic(t)
			main, _ := cloned(t)
			req := worktreeRequest(t, main, "fix-a")
			c.set(t, main, &req)
			before := gitSays(t, main, "worktree", "list")
			l := &fakeLauncher{}
			_, err := Worker(context.Background(), req, testDeps(l))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one saying %q", err, c.want)
			}
			if len(l.specs) != 0 || len(records(t)) != 0 {
				t.Errorf("launched %d, records %d, want none", len(l.specs), len(records(t)))
			}
			if after := gitSays(t, main, "worktree", "list"); after != before {
				t.Errorf("worktrees = %q, were %q", after, before)
			}
		})
	}
}

func TestWorktreeDryRunMakesAndFetchesNothing(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	before := gitSays(t, main, "rev-parse", "origin/main")
	req := worktreeRequest(t, main, "fix-a")
	req.DryRun = true
	res, err := Worker(context.Background(), req, testDeps(&fakeLauncher{}))
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	if _, err := os.Lstat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a dry run made %s (%v)", wt, err)
	}
	if after := gitSays(t, main, "rev-parse", "origin/main"); after != before {
		t.Errorf("a dry run fetched: origin/main %s, was %s", after, before)
	}
	if res.Worktree == nil || res.Worktree.Path != wt || !strings.Contains(res.Script, wt) {
		t.Errorf("result = %+v, script:\n%s", res.Worktree, res.Script)
	}
}

func TestFailedSpawnSaysTheWorktreeIsThere(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		want    string
		records int
	}{
		{"refused launch", errors.New("no tab"), "remove it with: git -C", 0},
		{"maybe started", launch.ErrMaybeStarted, "may run in it", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hermetic(t)
			main, _ := cloned(t)
			req := worktreeRequest(t, main, "fix-a")
			_, err := Worker(context.Background(), req, testDeps(&fakeLauncher{err: c.err}))
			wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
			if err == nil || !errors.Is(err, c.err) || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), wt) {
				t.Fatalf("err = %v, want %q about %s", err, c.want, wt)
			}
			if !isDir(wt) {
				t.Errorf("qm removed the worktree %s", wt)
			}
			if got := len(records(t)); got != c.records {
				t.Errorf("records = %d, want %d", got, c.records)
			}
		})
	}
}

// copied replaces cloneFile with one that records its pairs, relative to the
// main checkout and the worktree, and copies nothing.
func copied(t *testing.T, main, wt string, fail string) *[]string {
	t.Helper()
	var got []string
	old := cloneFile
	t.Cleanup(func() { cloneFile = old })
	cloneFile = func(_ context.Context, src, dst string) error {
		s, err := filepath.Rel(main, src)
		if err != nil {
			return err
		}
		d, err := filepath.Rel(wt, dst)
		if err != nil {
			return err
		}
		if s != d {
			t.Errorf("copied %s to %s", s, d)
		}
		if s == fail {
			return errors.New("disk full")
		}
		got = append(got, s)
		return nil
	}
	return &got
}

func TestWorktreeIncludeCopies(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	outside := filepath.Join(t.TempDir(), "secret")
	writeFile(t, outside, "s\n")
	for _, f := range []string{
		".env", "src/b.local", "node_modules/p/index.js", "node_modules/q/index.js",
		"secrets/keep.env", "secrets/other.txt", "scratch.txt",
		".claude/worktrees/old/node_modules/x",
	} {
		writeFile(t, filepath.Join(main, f), "x\n")
	}
	writeFile(t, filepath.Join(main, ".claude", "settings.local.json"), "{}\n")
	if err := os.Symlink(outside, filepath.Join(main, "out.local")); err != nil {
		t.Fatal(err)
	}
	git(t, main, "worktree", "add", "-q", "-b", "nested", filepath.Join(main, "node_modules", "wt"))
	// scratch.txt matches but is not ignored; src/a.txt is tracked.
	writeFile(t, filepath.Join(main, ".worktreeinclude"),
		"# what a worktree needs\n.env\n*.local\nnode_modules/\nsecrets/*.env\nscratch.txt\n.claude/\nsrc/a.txt\n../elsewhere\n")
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	got := copied(t, main, wt, "src/b.local")
	res, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), testDeps(&fakeLauncher{}))
	if err != nil {
		t.Fatalf("Worker: %v (a failed copy must not stop the spawn)", err)
	}
	slices.Sort(*got)
	// Single files: git lists none of these folders as one entry, and
	// node_modules holds a worktree.
	want := []string{".claude/settings.local.json", ".env", "node_modules/p/index.js", "node_modules/q/index.js", "secrets/keep.env"}
	if !slices.Equal(*got, want) {
		t.Errorf("copied = %q, want %q", *got, want)
	}
	notes := strings.Join(res.Notes, "\n")
	for _, w := range []string{
		`"src/a.txt" is tracked`, `"../elsewhere" leaves the repository`, "out.local",
		"node_modules/wt", "src/b.local was not copied: disk full",
	} {
		if !strings.Contains(notes, w) {
			t.Errorf("notes lack %q:\n%s", w, notes)
		}
	}
	for _, n := range res.Notes {
		if strings.Contains(n, "\n") || strings.Contains(n, ".claude/worktrees/old") {
			t.Errorf("note %q", n)
		}
	}
}

func TestWorktreeIncludeCopiesForReal(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	writeFile(t, filepath.Join(main, ".env"), "A=1\n")
	writeFile(t, filepath.Join(main, "node_modules", "p", "index.js"), "p\n")
	if err := os.Symlink("index.js", filepath.Join(main, "node_modules", "p", "main.js")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(main, ".worktreeinclude"), ".env\nnode_modules/\n")
	res, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), testDeps(&fakeLauncher{}))
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	for f, want := range map[string]string{".env": "A=1\n", "node_modules/p/index.js": "p\n"} {
		b, err := os.ReadFile(filepath.Join(wt, f))
		if err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; notes %q", f, b, err, res.Notes)
		}
	}
	if to, err := os.Readlink(filepath.Join(wt, "node_modules", "p", "main.js")); err != nil || to != "index.js" {
		t.Errorf("the link was not copied as a link: %q, %v", to, err)
	}
	if s := gitSays(t, wt, "status", "--porcelain"); s != "" {
		t.Errorf("the worktree is not clean: %s", s)
	}
}

func TestWorktreeWithoutIncludeCopiesNothing(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	writeFile(t, filepath.Join(main, ".env"), "A=1\n")
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	got := copied(t, main, wt, "")
	res, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), testDeps(&fakeLauncher{}))
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	if len(*got) != 0 || len(res.Notes) != 0 {
		t.Errorf("copied %q, notes %q, want none", *got, res.Notes)
	}
}

// A base that has a path the include names keeps its own file, and a link in
// the worktree never leads a copy out of it.
func TestWorktreeIncludeOverwritesNothing(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	outside := t.TempDir()
	git(t, main, "checkout", "-q", "-b", "other-base")
	writeFile(t, filepath.Join(main, "conf.local"), "from the base\n")
	if err := os.Symlink(outside, filepath.Join(main, "secrets")); err != nil {
		t.Fatal(err)
	}
	git(t, main, "add", "-f", "conf.local", "secrets")
	git(t, main, "commit", "-q", "-m", "base")
	git(t, main, "checkout", "-q", "main")
	writeFile(t, filepath.Join(main, "conf.local"), "from the checkout\n")
	writeFile(t, filepath.Join(main, "secrets", "k.env"), "k\n")
	writeFile(t, filepath.Join(main, ".worktreeinclude"), "conf.local\nsecrets/\n")
	req := worktreeRequest(t, main, "fix-a")
	req.Base = "other-base"
	res, err := Worker(context.Background(), req, testDeps(&fakeLauncher{}))
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(main, ".claude", "worktrees", "fix-a", "conf.local"))
	if err != nil || string(b) != "from the base\n" {
		t.Errorf("conf.local = %q, %v", b, err)
	}
	if left, err := os.ReadDir(outside); err != nil || len(left) != 0 {
		t.Errorf("outside the worktree: %v, %v", left, err)
	}
	notes := strings.Join(res.Notes, "\n")
	for _, w := range []string{"conf.local", "secrets/k.env"} {
		if !strings.Contains(notes, w) {
			t.Errorf("notes lack %q:\n%s", w, notes)
		}
	}
}

// A repository can track .claude as a link: qm makes no worktree through one.
func TestWorktreeRefusesALinkedParent(t *testing.T) {
	for _, link := range []string{".claude", ".claude/worktrees"} {
		t.Run(link, func(t *testing.T) {
			hermetic(t)
			main, _ := cloned(t)
			outside := t.TempDir()
			mkdir(t, filepath.Dir(filepath.Join(main, link)))
			if err := os.Symlink(outside, filepath.Join(main, link)); err != nil {
				t.Fatal(err)
			}
			l := &fakeLauncher{}
			_, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), testDeps(l))
			if err == nil || !strings.Contains(err.Error(), "not a folder of its own") {
				t.Fatalf("err = %v, want the link refused", err)
			}
			if left, err := os.ReadDir(outside); err != nil || len(left) != 0 {
				t.Errorf("outside the checkout: %v, %v", left, err)
			}
			if len(l.specs) != 0 || gitSays(t, main, "branch", "--list", "fix-a") != "" {
				t.Errorf("launched %d, or a branch was made", len(l.specs))
			}
		})
	}
}

// An empty folder that appears after planning is not taken over.
func TestWorktreeRefusesAFolderThatAppeared(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	l := &fakeLauncher{}
	deps := testDeps(l)
	// Asked between the planning and the making of the worktree.
	deps.Trusted = func(string) (bool, error) {
		mkdir(t, wt)
		return true, nil
	}
	_, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), deps)
	if err == nil || !strings.Contains(err.Error(), "exists already") {
		t.Fatalf("err = %v, want the folder refused", err)
	}
	if len(l.specs) != 0 || !isDir(wt) || gitSays(t, main, "branch", "--list", "fix-a") != "" {
		t.Errorf("launched %d, folder there %v, or a branch was made", len(l.specs), isDir(wt))
	}
}

// A failed git worktree add is told by what it left, and no forced removal is
// recommended.
func TestFailedWorktreeAddSaysWhatIsThere(t *testing.T) {
	cases := []struct {
		name         string
		fail         func(t *testing.T, main string)
		want, unwant []string
		left         os.FileMode // what is at the folder after, 0 for nothing
	}{
		{"the checkout fails", func(t *testing.T, main string) {
			git(t, main, "config", "filter.boom.smudge", "false")
			git(t, main, "config", "filter.boom.required", "true")
			writeFile(t, filepath.Join(main, ".git", "info", "attributes"), "* filter=boom\n")
		}, []string{
			"the folder is not there", "git lists no worktree there", "branch fix-a is there", "branch -d fix-a",
		}, []string{"worktree remove", "-D"}, 0},
		{"a hook fails", func(t *testing.T, main string) {
			hook := writeFile(t, filepath.Join(main, ".git", "hooks", "post-checkout"), "#!/bin/sh\nexit 1\n")
			if err := os.Chmod(hook, 0o755); err != nil {
				t.Fatal(err)
			}
		}, []string{
			"the folder is there", "git lists it as a worktree", "branch fix-a is there", "worktree remove", "branch -d fix-a",
		}, []string{"-D"}, os.ModeDir},
		{"the folder is left empty", func(t *testing.T, main string) {
			postCheckout(t, main, "find . -mindepth 1 -delete")
		}, []string{"the folder is not there", "branch fix-a is there"}, []string{"-D"}, 0},
		{"a file takes the folder's place", func(t *testing.T, main string) {
			postCheckout(t, main, `d=$(pwd); cd ..; mv "$d" "$d.moved"; echo mine > "$d"`)
		}, []string{"fix-a is there and is no folder", "branch fix-a is there"}, []string{"-D", "worktree remove"}, 0o600},
		{"another folder takes its place", func(t *testing.T, main string) {
			postCheckout(t, main, `d=$(pwd); cd ..; mv "$d" "$d.moved"; mkdir "$d"`)
		}, []string{"the folder is there"}, []string{"-D"}, os.ModeDir},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hermetic(t)
			main, _ := cloned(t)
			c.fail(t, main)
			wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
			l := &fakeLauncher{}
			_, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), testDeps(l))
			if err == nil || len(l.specs) != 0 {
				t.Fatalf("err = %v, launched %d", err, len(l.specs))
			}
			// The paths of the fixture hold no -D of their own.
			said := strings.ReplaceAll(err.Error(), filepath.Dir(main), "~")
			for _, w := range c.want {
				if !strings.Contains(said, w) {
					t.Errorf("error lacks %q: %s", w, said)
				}
			}
			for _, w := range c.unwant {
				if strings.Contains(said, w) {
					t.Errorf("error says %q: %s", w, said)
				}
			}
			fi, lerr := os.Lstat(wt)
			switch {
			case c.left == 0 && !errors.Is(lerr, os.ErrNotExist):
				t.Errorf("the empty reservation is still there: %v", lerr)
			case c.left != 0 && (lerr != nil || fi.Mode().Type() != c.left&os.ModeType):
				t.Errorf("what took the folder's place was removed: %v", lerr)
			}
		})
	}
}

// A clone whose fetch refspec leaves out the default branch still starts from
// what origin has now.
func TestWorktreeFetchesTheDefaultBranchByName(t *testing.T) {
	hermetic(t)
	main, newest := cloned(t)
	git(t, main, "config", "remote.origin.fetch", "+refs/heads/none/*:refs/remotes/origin/none/*")
	git(t, main, "update-ref", "-d", "refs/remotes/origin/main")
	if _, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), testDeps(&fakeLauncher{})); err != nil {
		t.Fatalf("Worker: %v", err)
	}
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	if got := gitSays(t, wt, "rev-parse", "HEAD"); got != newest {
		t.Errorf("head = %s, want origin's %s", got, newest)
	}
}

// linked is a worktree of main outside it, one commit of its own ahead.
func linked(t *testing.T, main string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(main), "linked")
	git(t, main, "worktree", "add", "-q", "-b", "side", dir)
	commit(t, dir, "side")
	return dir
}

func TestWorktreeBaseIsResolvedInTheCallersFolder(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	side := linked(t, main)
	req := worktreeRequest(t, side, "fix-a")
	req.Base = "HEAD"
	if _, err := Worker(context.Background(), req, testDeps(&fakeLauncher{})); err != nil {
		t.Fatalf("Worker: %v", err)
	}
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	if got, want := gitSays(t, wt, "rev-parse", "HEAD"), gitSays(t, side, "rev-parse", "HEAD"); got != want {
		t.Errorf("head = %s, want the HEAD of the caller's folder %s", got, want)
	}
}

func TestWorktreeIncludeIsReadOnlyFromASmallRegularFile(t *testing.T) {
	cases := []struct {
		name string
		make func(t *testing.T, include string)
	}{
		{"a link", func(t *testing.T, include string) {
			to := writeFile(t, filepath.Join(t.TempDir(), "list"), ".env\n")
			if err := os.Symlink(to, include); err != nil {
				t.Fatal(err)
			}
		}},
		{"a pipe", func(t *testing.T, include string) {
			if out, err := exec.Command("mkfifo", include).CombinedOutput(); err != nil {
				t.Fatalf("mkfifo: %v: %s", err, out)
			}
		}},
		{"over 1 MiB", func(t *testing.T, include string) {
			writeFile(t, include, ".env\n"+strings.Repeat("#", 1<<20))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hermetic(t)
			main, _ := cloned(t)
			writeFile(t, filepath.Join(main, ".env"), "A=1\n")
			c.make(t, filepath.Join(main, ".worktreeinclude"))
			wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
			got := copied(t, main, wt, "")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := Worker(ctx, worktreeRequest(t, main, "fix-a"), testDeps(&fakeLauncher{}))
			if err != nil {
				t.Fatalf("Worker: %v", err)
			}
			if len(*got) != 0 || len(res.Notes) != 1 || !strings.Contains(res.Notes[0], ".worktreeinclude: nothing was copied") {
				t.Errorf("copied %q, notes %q", *got, res.Notes)
			}
		})
	}
}

// A folder is copied in one call only when git lists it as one ignored entry.
func TestWorktreeIncludeCopiesAWholeFolderOnlyWhenGitListsIt(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	writeFile(t, filepath.Join(main, "node_modules", "p", "index.js"), "p\n")
	writeFile(t, filepath.Join(main, "logs", "a.local"), "a\n")
	// An empty folder beside the file: git lists the file, not logs/.
	mkdir(t, filepath.Join(main, "logs", "empty"))
	writeFile(t, filepath.Join(main, ".worktreeinclude"), "*.local\nnode_modules/\n")
	wt := filepath.Join(main, ".claude", "worktrees", "fix-a")
	got := copied(t, main, wt, "")
	if _, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), testDeps(&fakeLauncher{})); err != nil {
		t.Fatalf("Worker: %v", err)
	}
	slices.Sort(*got)
	if want := []string{"logs/a.local", "node_modules"}; !slices.Equal(*got, want) {
		t.Errorf("copied = %q, want %q", *got, want)
	}
}

func TestWorktreeCopyThatFailsPartWay(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	writeFile(t, filepath.Join(main, "node_modules", "p", "index.js"), "p\n")
	writeFile(t, filepath.Join(main, ".worktreeinclude"), "node_modules/\n")
	old := cloneFile
	t.Cleanup(func() { cloneFile = old })
	cloneFile = func(_ context.Context, _, dst string) error {
		writeFile(t, filepath.Join(dst, "half"), "h")
		return errors.New("disk full")
	}
	res, err := Worker(context.Background(), worktreeRequest(t, main, "fix-a"), testDeps(&fakeLauncher{}))
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	at := filepath.Join(main, ".claude", "worktrees", "fix-a", "node_modules")
	notes := strings.Join(res.Notes, "\n")
	for _, w := range []string{"disk full", at + " may be incomplete", "remove it or install again"} {
		if !strings.Contains(notes, w) {
			t.Errorf("notes lack %q:\n%s", w, notes)
		}
	}
	if strings.Contains(notes, "was not copied") {
		t.Errorf("notes say it was not copied, but part of it is there:\n%s", notes)
	}
}

// projectServer makes a project_mcp file in main only and configures it for
// main, as the worktree's base does not have it.
func projectServer(t *testing.T, cfg *config.Config, main string) {
	t.Helper()
	file := filepath.Join(main, "secrets", "mcp.json")
	mkdir(t, filepath.Dir(file))
	copyFixture(t, "mcp/repo.json", file)
	cfg.ProjectMCP = map[string]string{main: "secrets/mcp.json"}
}

// A worker in a worktree gets the main checkout's project_mcp at planning, at
// the launch guard and at a restore: with --worktree, and in a worktree it did
// not get from qm.
func TestWorktreeTakesProjectMCPOfTheMainCheckout(t *testing.T) {
	for _, c := range []struct {
		name string
		req  func(t *testing.T, main string) (req WorkerRequest, runsIn string)
	}{
		{"--worktree from the main checkout", func(t *testing.T, main string) (WorkerRequest, string) {
			return worktreeRequest(t, main, "fix-a"), filepath.Join(main, ".claude", "worktrees", "fix-a")
		}},
		{"--worktree from a linked worktree", func(t *testing.T, main string) (WorkerRequest, string) {
			return worktreeRequest(t, linked(t, main), "fix-a"), filepath.Join(main, ".claude", "worktrees", "fix-a")
		}},
		{"a worktree of the worker's own", func(t *testing.T, main string) (WorkerRequest, string) {
			side := linked(t, main)
			return request(t, side, "fix"), side
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hermetic(t)
			main, _ := cloned(t)
			deps := testDeps(&fakeLauncher{})
			projectServer(t, &deps.Config, main)
			req, runsIn := c.req(t, main)
			res, err := Worker(context.Background(), req, deps)
			if err != nil {
				t.Fatalf("Worker: %v", err)
			}
			servers := res.Decision.Profile.MCP
			if len(servers) != 1 {
				t.Fatalf("planned servers = %+v, want the project's one", servers)
			}
			// The launch guard, on the line of the launch script, run where
			// the script runs it.
			line := claudeLine(*res.Decision.Profile, res.Decision.Tier, req.Name, briefFile{}, "")
			i := slices.Index(line, "--")
			if i < 0 || !slices.Contains(line[:i], "mcp-launch") {
				t.Fatalf("line %q has no launch guard", line)
			}
			if err := GuardLaunch(deps.Config, servers, runsIn, line[i+1:]); err != nil {
				t.Errorf("launch guard in %s: %v", runsIn, err)
			}
			prof, warning := RestoreMCP(deps.Config, *res.Decision.Profile, runsIn)
			if warning != "" || len(prof.MCP) != 1 {
				t.Errorf("restore in %s: %+v, %q", runsIn, prof.MCP, warning)
			}
		})
	}
}

// The plugin settings of a --worktree worker are the main checkout's, also
// when the caller stands in another worktree.
func TestWorktreeTakesPluginSettingsOfTheMainCheckout(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	writeFile(t, filepath.Join(main, ".claude", "settings.json"), `{"enabledPlugins":{"of-main@m":true}}`)
	side := linked(t, main)
	writeFile(t, filepath.Join(side, ".claude", "settings.json"), `{"enabledPlugins":{"of-side@m":true}}`)
	res, err := Worker(context.Background(), worktreeRequest(t, side, "fix-a"), testDeps(&fakeLauncher{}))
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	all := append(slices.Clone(res.Decision.Profile.PluginsOn), res.Decision.Profile.PluginsOff...)
	if !slices.Contains(all, "of-main@m") || slices.Contains(all, "of-side@m") {
		t.Errorf("plugins = %q, want the main checkout's", all)
	}
}

// postCheckout makes git worktree add fail after script ran in the new folder.
func postCheckout(t *testing.T, main, script string) {
	t.Helper()
	hook := writeFile(t, filepath.Join(main, ".git", "hooks", "post-checkout"), "#!/bin/sh\n"+script+"\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
}

// The worker started in a submodule's subfolder is checked at its launch and
// its restore on the folder planning used, the submodule's top.
func TestProjectMCPFromASubmodulesSubfolder(t *testing.T) {
	w := newMCPWorld(t)
	main, _ := cloned(t)
	lib, _ := cloned(t)
	writeFile(t, filepath.Join(lib, "pkg", "a.txt"), "a\n")
	commit(t, lib, "pkg")
	git(t, main, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
	top := filepath.Join(main, "lib")
	w.cfg.ProjectMCP = map[string]string{top: w.repoMCP}
	deps := testDeps(&fakeLauncher{})
	deps.Config = w.cfg
	in := filepath.Join(top, "pkg")
	res, err := Worker(context.Background(), request(t, in, "fix"), deps)
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	servers := res.Decision.Profile.MCP
	if len(servers) != 1 {
		t.Fatalf("planned servers = %+v, want the project's one", servers)
	}
	line := claudeLine(*res.Decision.Profile, res.Decision.Tier, "task-a", briefFile{}, "")
	if err := GuardLaunch(w.cfg, servers, in, line[slices.Index(line, "--")+1:]); err != nil {
		t.Errorf("launch guard: %v", err)
	}
	if prof, warning := RestoreMCP(w.cfg, *res.Decision.Profile, in); warning != "" || len(prof.MCP) != 1 {
		t.Errorf("restore: %+v, %q", prof.MCP, warning)
	}
}

// The main checkout gives project_mcp and the plugins; the settings the
// connector guard reads stay those of the caller's checkout.
func TestWorktreeGuardReadsTheCallersSettings(t *testing.T) {
	w := newMCPWorld(t)
	main, _ := cloned(t)
	// Not tracked: the linked checkout has no such file.
	writeFile(t, filepath.Join(main, ".claude", "settings.json"), `{"allowedMcpServers":[{"serverName":"other"}]}`)
	spawn := func(cwd, name string) error {
		req := worktreeRequest(t, cwd, name)
		req.MCP = MCPRequest{Given: []string{"mail"}}
		deps := testDeps(&fakeLauncher{})
		deps.Config = w.cfg
		_, err := Worker(context.Background(), req, deps)
		return err
	}
	if err := spawn(main, "fix-a"); !errors.Is(err, ErrMCPGuard) {
		t.Fatalf("from the main checkout: %v, want its settings to refuse", err)
	}
	if err := spawn(linked(t, main), "fix-b"); err != nil {
		t.Errorf("from a linked checkout without that file: %v", err)
	}
}

// A key of project_plugins names the main checkout for a --worktree worker.
func TestWorktreeTakesProjectPluginsOfTheMainCheckout(t *testing.T) {
	hermetic(t)
	main, _ := cloned(t)
	deps := testDeps(&fakeLauncher{})
	deps.Config.ProjectPlugins = map[string][]string{main: {"kept@m"}}
	res, err := Worker(context.Background(), worktreeRequest(t, linked(t, main), "fix-a"), deps)
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	if !slices.Contains(res.Decision.Profile.PluginsOn, "kept@m") {
		t.Errorf("plugins on = %q, want the main checkout's kept@m", res.Decision.Profile.PluginsOn)
	}
}

// readBounded stops one byte past what it may read, however long the file is
// by then.
func TestReadBoundedRefusesTheExtraByte(t *testing.T) {
	if b, err := readBounded(strings.NewReader(strings.Repeat("#", includeMax))); err != nil || len(b) != includeMax {
		t.Errorf("a file of the limit: %d bytes, %v", len(b), err)
	}
	r := strings.NewReader(strings.Repeat("#", 3*includeMax))
	if _, err := readBounded(r); err == nil {
		t.Error("a longer file was taken")
	}
	if read := 3*includeMax - r.Len(); read > includeMax+1 {
		t.Errorf("%d bytes were read", read)
	}
}
