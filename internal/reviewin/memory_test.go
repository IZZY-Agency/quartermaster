package reviewin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// stubLB puts a script named lb first on PATH, which records the arguments of
// each call, one a line, and then runs body; it returns the file of the
// arguments.
func stubLB(t *testing.T, body string) (args string) {
	t.Helper()
	bin := t.TempDir()
	args = filepath.Join(t.TempDir(), "args.txt")
	writeStub(t, filepath.Join(bin, "lb"), "printf '%s\\n' \"$@\" >> '"+args+"'\n"+body)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return args
}

func writeStub(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

const answer = "# Memory · areas core\n\n## Decisions\nd-0001#1 A file stays short.\n"

// answering is a stub body that answers with text.
func answering(t *testing.T, text string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "answer.md")
	put(t, file, []byte(text))
	return "cat '" + file + "'"
}

// memoryRepo has main with a.txt, old.txt and the files of base, and branch
// work, which edits a.txt, renames old.txt and writes the files of head.
func memoryRepo(t *testing.T, base, head map[string]string) string {
	t.Helper()
	noPR(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main")
	put(t, filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"))
	put(t, filepath.Join(dir, "old.txt"), []byte("same\n"))
	for name, text := range base {
		put(t, filepath.Join(dir, name), []byte(text))
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "first")
	gitRun(t, dir, "checkout", "-q", "-b", "work")
	put(t, filepath.Join(dir, "a.txt"), []byte("three\n"))
	gitRun(t, dir, "mv", "old.txt", "new.txt")
	for name, text := range head {
		put(t, filepath.Join(dir, name), []byte(text))
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "second")
	return dir
}

// lorebook is the memory of a repository that keeps one.
func lorebook() map[string]string {
	return map[string]string{MemoryConfig: "format = 1\nroot = \".lorebook\"   # the export\n", ".lorebook/decisions/d-0001.md": "base decision\n"}
}

func changeOf(t *testing.T, dir string) *Change {
	t.Helper()
	rng, err := ParseRange(dir, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := BuildChange(dir, rng)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// capture runs WriteMemory for dir's branch into a new folder, which it
// returns with the memory file's content ("" when there is none).
func capture(t *testing.T, dir string) (job, got, why string) {
	t.Helper()
	c := changeOf(t, dir)
	job = t.TempDir()
	why = c.WriteMemory(job)
	b, err := os.ReadFile(filepath.Join(job, MemoryFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Logf("memory file: %v", err)
	}
	// Nothing else stays: no snapshot, no home of lb.
	entries, err := os.ReadDir(job)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != MemoryFile {
			t.Errorf("left in the job folder: %s", e.Name())
		}
	}
	return job, string(b), why
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func TestWriteMemory(t *testing.T) {
	head := map[string]string{".lorebook/decisions/d-0001.md": "head decision\n", ".lorebook/decisions/d-0002.md": "added by the change\n"}
	dir := memoryRepo(t, lorebook(), head)
	// The checkout is not what lb reads: an uncommitted record is not there.
	put(t, filepath.Join(dir, ".lorebook", "decisions", "d-0003.md"), []byte("untracked\n"))
	seen := filepath.Join(t.TempDir(), "seen")
	args := stubLB(t, "{ pwd; find \"$2\" -type f | sort; cat \"$2/.lorebook/decisions/d-0001.md\"; } > '"+seen+"'\n"+answering(t, answer))
	before := gitOut(t, dir, "status", "--porcelain")

	job, got, why := capture(t, dir)
	if got != answer || why != "" {
		t.Fatalf("memory %q, why %q", got, why)
	}
	if fi, err := os.Stat(filepath.Join(job, MemoryFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("memory file: %v, %v", fi, err)
	}
	b, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	snap := lines[1]
	// The files of the change: a renamed one as the removed and the added
	// path, and after "--", so none is read as an option.
	want := []string{"-C", snap, "context", "--budget", "2000", "--",
		".lorebook/decisions/d-0001.md", ".lorebook/decisions/d-0002.md", "a.txt", "new.txt", "old.txt"}
	if !slices.Equal(lines, want) {
		t.Errorf("lb was given %q, want %q", lines, want)
	}
	if !strings.HasPrefix(snap, job+string(filepath.Separator)) {
		t.Errorf("lb ran in %s, outside the job folder %s", snap, job)
	}
	s, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	// The memory of the base, run from its own folder.
	real, err := filepath.EvalSymlinks(job)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"/" + filepath.Base(snap) + "\n", filepath.Join(snap, ".lorebook/decisions/d-0001.md"), filepath.Join(snap, MemoryConfig), "base decision"} {
		if !strings.Contains(string(s), w) {
			t.Errorf("lb saw %q (job %s), lacks %q", s, real, w)
		}
	}
	for _, w := range []string{"head decision", "d-0002", "d-0003", "a.txt"} {
		if strings.Contains(string(s), w) {
			t.Errorf("lb saw %q of the change or the checkout:\n%s", w, s)
		}
	}
	if after := gitOut(t, dir, "status", "--porcelain"); after != before {
		t.Errorf("the checkout changed: %q, was %q", after, before)
	}
}

// Nothing of qm's environment reaches lb: it gets one built from nothing.
func TestWriteMemoryBuildsTheEnvironment(t *testing.T) {
	dir := memoryRepo(t, lorebook(), nil)
	seen := filepath.Join(t.TempDir(), "env")
	stubLB(t, "env > '"+seen+"'\n"+answering(t, answer))
	t.Setenv("SOME_TOKEN", "x")
	t.Setenv("GIT_DIR", "/nowhere")
	t.Setenv("DYLD_INSERT_LIBRARIES", "")
	job, got, why := capture(t, dir)
	if got != answer {
		t.Fatalf("memory %q, why %q", got, why)
	}
	b, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		k, v, _ := strings.Cut(l, "=")
		env[k] = v
	}
	for _, k := range []string{"SOME_TOKEN", "GIT_DIR", "DYLD_INSERT_LIBRARIES", "XDG_RUNTIME_DIR", "USER"} {
		if _, ok := env[k]; ok {
			t.Errorf("lb inherited %s", k)
		}
	}
	if env["PATH"] != memoryPath {
		t.Errorf("PATH %q, want %q", env["PATH"], memoryPath)
	}
	// Where lb keeps its store, on macOS and on Linux, and temporary files.
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "TMPDIR", "GIT_CEILING_DIRECTORIES"} {
		if !strings.HasPrefix(env[k], job+string(filepath.Separator)) {
			t.Errorf("%s %q is not in the job folder %s", k, env[k], job)
		}
	}
}

func TestWriteMemoryAddsNothing(t *testing.T) {
	// A PATH that has git and no lb.
	noLB := func(t *testing.T) {
		git, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
	}
	short := func(t *testing.T) {
		old := memoryTimeout
		memoryTimeout = 2 * time.Second
		t.Cleanup(func() { memoryTimeout = old })
	}
	stub := func(body string) func(t *testing.T) {
		return func(t *testing.T) { stubLB(t, body) }
	}
	for _, c := range []struct {
		name string
		lb   func(t *testing.T)
		note []string
	}{
		{"no lb", noLB, []string{"lb is not on PATH"}},
		{"empty", stub("printf ' \\n\\n'"), []string{nothingRecorded}},
		{"a heading only", func(t *testing.T) { stubLB(t, answering(t, "# Memory · areas core\n\n")) }, []string{nothingRecorded}},
		{"error", stub("echo 'lb: the store cannot be opened' >&2\nexit 1"), []string{"failed", "exit status 1", "the store cannot be opened"}},
		{"exit 6 of another kind", stub(refusing(`{"error":"the export cannot be read","exit":6}`)), []string{"failed", "exit status 6", "the export cannot be read"}},
		{"timeout", func(t *testing.T) { short(t); stubLB(t, answering(t, answer)+"\nsleep 30") }, []string{"did not end within 2s"}},
		{"too much", stub("head -c 2000000 /dev/zero"), []string{"more than"}},
		{"too much on stderr", stub("head -c 5000000 /dev/zero >&2"), []string{"more than"}},
		{"a long line on stderr", stub("head -c 5000 /dev/zero | tr '\\0' e >&2\nprintf '\\033[31mred\\n' >&2\nexit 1"), []string{"failed", "eee"}},
		{"a probe that fails", stub("case \" $* \" in *\" --json \"*) echo '" + overBudget(2900) + "'; exit 1;; *) exit 6;; esac"), []string{"failed", "exit status 6"}},
		{"a probe that runs late", func(t *testing.T) {
			short(t)
			stubLB(t, "case \" $* \" in *\" --json \"*) echo '"+overBudget(9000)+"'; sleep 30;; *) exit 6;; esac")
		}, []string{"did not end within 2s"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := memoryRepo(t, lorebook(), nil)
			c.lb(t)
			start := time.Now()
			_, got, why := capture(t, dir)
			if d := time.Since(start); d > 8*time.Second {
				t.Errorf("took %v", d)
			}
			if got != "" {
				t.Errorf("a memory file of %d bytes", len(got))
			}
			for _, want := range c.note {
				if !strings.Contains(why, want) {
					t.Errorf("note %q lacks %q", why, want)
				}
			}
			if strings.ContainsAny(why, "\n\x1b\x00") || len(why) > 600 {
				t.Errorf("note is not one short clean line (%d bytes): %q", len(why), why)
			}
		})
	}
}

// lb's group is ended, a child of lb with it: at the deadline, and also when
// lb itself has exited.
func TestWriteMemoryEndsTheGroup(t *testing.T) {
	old := memoryTimeout
	memoryTimeout = 3 * time.Second
	t.Cleanup(func() { memoryTimeout = old })
	for name, stub := range map[string]string{
		"lb waits for it":                  "sleep 30 &\necho $! > \"$PIDS/child\"\necho $$ > \"$PIDS/lb\"\nwait",
		"it holds the output":              "sleep 30 &\necho $! > \"$PIDS/child\"",
		"it has closed the output streams": "sleep 30 >/dev/null 2>&1 &\necho $! > \"$PIDS/child\"",
	} {
		t.Run(name, func(t *testing.T) {
			dir := memoryRepo(t, lorebook(), nil)
			pids := t.TempDir()
			// lb gets none of the test's environment: the folder is written in.
			stubLB(t, "PIDS='"+pids+"'\n"+answering(t, answer)+"\n"+stub)
			start := time.Now()
			capture(t, dir)
			if d := time.Since(start); d > 8*time.Second {
				t.Errorf("took %v", d)
			}
			files, err := os.ReadDir(pids)
			if err != nil || len(files) == 0 {
				t.Fatalf("no pid written (%v)", err)
			}
			for _, f := range files {
				gone(t, f.Name(), filepath.Join(pids, f.Name()))
			}
		})
	}
}

// gone fails the test when the process whose pid file holds is still there.
func gone(t *testing.T, what, file string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Errorf("%s of lb is still running", what)
}

// refusing is a stub body that exits 6, as lb does, with report as the answer
// to --json and the same refusal in words without it.
func refusing(report string) string {
	return "case \" $* \" in *\" --json \"*) echo '" + report + "';; *) echo 'lb: refused' >&2;; esac\nexit 6"
}

// overBudget is lb 0.2.0's report of mandatory rules that do not fit.
func overBudget(minimum int) string {
	return fmt.Sprintf(`{"error":"a budget of 2000 tokens is too small","exit":6,"budget":2000,"minimum_budget":%d}`, minimum)
}

// budgets are the --budget values of the stub's calls, a --json one marked.
func budgets(t *testing.T, args string) string {
	t.Helper()
	b, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	lines := strings.Split(string(b), "\n")
	json := ""
	for i, l := range lines {
		switch l {
		case "--json":
			json = " json"
		case "--budget":
			out = append(out, lines[i+1])
		case "--":
			out[len(out)-1] += json
			json = ""
		}
	}
	return strings.Join(out, ", ")
}

// Nothing recorded is the normal case, not a failure of lb.
func TestWriteMemoryNothingRecordedForTheFiles(t *testing.T) {
	dir := memoryRepo(t, lorebook(), nil)
	args := stubLB(t, refusing(`{"error":"no area matches these paths and no decision links to them: give --area or --query","exit":6}`))
	_, got, why := capture(t, dir)
	if got != "" || why != "review memory: none, "+nothingRecorded {
		t.Errorf("memory %q, note %q", got, why)
	}
	if got := budgets(t, args); got != "2000, 2000 json" {
		t.Errorf("calls %q", got)
	}
}

func TestWriteMemoryRaisesTheBudgetForTheMandatoryRules(t *testing.T) {
	for _, minimum := range []int{2900, 8000} {
		dir := memoryRepo(t, lorebook(), nil)
		args := stubLB(t, fmt.Sprintf("case \" $* \" in *\" --budget %d \"*) %s; exit;; esac\n", minimum, answering(t, answer))+refusing(overBudget(minimum)))
		_, got, why := capture(t, dir)
		if got != answer || why != "" {
			t.Errorf("minimum %d: memory %q, note %q", minimum, got, why)
		}
		if got, want := budgets(t, args), fmt.Sprintf("2000, 2000 json, %d", minimum); got != want {
			t.Errorf("calls %q, want %q", got, want)
		}
	}
}

func TestWriteMemoryLeavesOutRulesAboveTheCap(t *testing.T) {
	dir := memoryRepo(t, lorebook(), nil)
	args := stubLB(t, refusing(overBudget(8001)))
	_, got, why := capture(t, dir)
	for _, want := range []string{"mandatory rules need 8001 tokens", "8000"} {
		if got != "" || !strings.Contains(why, want) {
			t.Errorf("note %q lacks %q", why, want)
		}
	}
	if got := budgets(t, args); got != "2000, 2000 json" {
		t.Errorf("calls %q", got)
	}
}

// A retry that fails is said, and not tried again.
func TestWriteMemoryRetriesOnce(t *testing.T) {
	dir := memoryRepo(t, lorebook(), nil)
	args := stubLB(t, refusing(overBudget(2900)))
	_, got, why := capture(t, dir)
	if got != "" || !strings.Contains(why, "failed") {
		t.Errorf("note %q", why)
	}
	if got := budgets(t, args); got != "2000, 2000 json, 2900" {
		t.Errorf("calls %q", got)
	}
}

// lb is not run at all when the base of the change has no memory qm can read
// for certain.
func TestWriteMemoryDoesNotRunLB(t *testing.T) {
	without := func(name string) map[string]string {
		m := lorebook()
		delete(m, name)
		return m
	}
	with := func(name, text string) map[string]string {
		m := lorebook()
		m[name] = text
		return m
	}
	for _, c := range []struct {
		name       string
		base, head map[string]string
		note       string
	}{
		{"no memory anywhere", nil, nil, "no project memory at the base of this change"},
		{"a memory the change brings", nil, lorebook(), "no project memory at the base of this change"},
		{"a root outside", with(MemoryConfig, "root = \"../other/.lorebook\"\n"), nil, "root"},
		{"an include", with(MemoryConfig, "root = \".lorebook\"\n[[include]]\npath = \"../x\"\n"), nil, "include"},
		{"no export", without(".lorebook/decisions/d-0001.md"), nil, nothingRecorded},
		{"a changed path with a backslash", lorebook(), map[string]string{`b\c.txt`: "x\n"}, "backslash"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := memoryRepo(t, c.base, c.head)
			args := stubLB(t, answering(t, answer))
			_, got, why := capture(t, dir)
			if got != "" || !strings.Contains(why, c.note) {
				t.Errorf("memory %q, note %q lacks %q", got, why, c.note)
			}
			if _, err := os.Stat(args); err == nil {
				t.Error("lb ran")
			}
		})
	}
}

// A symbolic link at the base is never written out, so none can lead lb out
// of the snapshot.
func TestWriteMemoryRefusesLinks(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	put(t, outside, []byte("root = \".lorebook\"\n"))
	for _, link := range []string{MemoryConfig, ".lorebook/decisions/d-0002.md", ".lorebook"} {
		t.Run(link, func(t *testing.T) {
			base := lorebook()
			switch link {
			case MemoryConfig:
				delete(base, MemoryConfig)
			case ".lorebook":
				delete(base, ".lorebook/decisions/d-0001.md")
			}
			dir := memoryRepo(t, base, nil)
			gitRun(t, dir, "checkout", "-q", "main")
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, link)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dir, link)); err != nil {
				t.Fatal(err)
			}
			gitRun(t, dir, "add", "-A")
			gitRun(t, dir, "commit", "-q", "-m", "link")
			gitRun(t, dir, "checkout", "-q", "work")
			gitRun(t, dir, "merge", "-q", "--no-edit", "main")
			args := stubLB(t, answering(t, answer))
			_, got, why := capture(t, dir)
			if got != "" || why == "" {
				t.Errorf("memory %q, note %q", got, why)
			}
			if _, err := os.Stat(args); err == nil {
				t.Error("lb ran")
			}
		})
	}
}

// An lb of the repository under review is code of the change under review.
func TestWriteMemoryRefusesAnLBOfTheRepository(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	body := ": > '" + ran + "'\n" + answering(t, answer)
	for name, setup := range map[string]func(t *testing.T, dir string){
		"inside it": func(t *testing.T, dir string) {
			writeStub(t, filepath.Join(dir, "bin", "lb"), body)
			t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		},
		"a link into it": func(t *testing.T, dir string) {
			writeStub(t, filepath.Join(dir, "bin", "tool"), body)
			bin := t.TempDir()
			if err := os.Symlink(filepath.Join(dir, "bin", "tool"), filepath.Join(bin, "lb")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		},
		"a link in it": func(t *testing.T, dir string) {
			real := filepath.Join(t.TempDir(), "tool")
			writeStub(t, real, body)
			put(t, filepath.Join(dir, "bin", "keep"), nil)
			if err := os.Symlink(real, filepath.Join(dir, "bin", "lb")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		},
		"a relative PATH entry": func(t *testing.T, dir string) {
			writeStub(t, filepath.Join(dir, "bin", "lb"), body)
			t.Chdir(dir)
			t.Setenv("PATH", "bin"+string(os.PathListSeparator)+os.Getenv("PATH"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := memoryRepo(t, lorebook(), nil)
			setup(t, dir)
			_, got, why := capture(t, dir)
			if got != "" || !strings.Contains(why, "lb") {
				t.Errorf("memory %q, note %q", got, why)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("the repository's lb ran")
				_ = os.Remove(ran)
			}
		})
	}
}

func TestWriteMemorySwitchedOff(t *testing.T) {
	dir := memoryRepo(t, lorebook(), nil)
	args := stubLB(t, answering(t, answer))
	c := changeOf(t, dir)
	c.MemoryOff = true
	job := t.TempDir()
	if why := c.WriteMemory(job); why != "review memory: none, review.memory is false" {
		t.Errorf("note %q", why)
	}
	if _, err := os.Stat(args); err == nil {
		t.Error("lb ran")
	}
}

// A memory file that cannot be written is left out, and nothing half written
// stays.
func TestWriteMemoryWriteFails(t *testing.T) {
	dir := memoryRepo(t, lorebook(), nil)
	stubLB(t, answering(t, answer))
	c := changeOf(t, dir)
	job := t.TempDir()
	put(t, filepath.Join(job, MemoryFile, "in the way"), nil)
	if why := c.WriteMemory(job); !strings.Contains(why, "cannot be written") {
		t.Errorf("note %q", why)
	}
	entries, err := os.ReadDir(job)
	if err != nil || len(entries) != 1 {
		t.Errorf("left in the job folder: %v (%v)", entries, err)
	}
}

func TestWriteMemoryCutsTheFileList(t *testing.T) {
	head := map[string]string{}
	for i := range maxMemoryFiles + 2 {
		head[fmt.Sprintf("many/f%03d.txt", i)] = "x\n"
	}
	dir := memoryRepo(t, lorebook(), head)
	args := stubLB(t, answering(t, answer))
	c := changeOf(t, dir)
	all := len(c.Paths)
	_, got, why := capture(t, dir)
	if !strings.HasSuffix(got, answer) || !strings.Contains(got, fmt.Sprintf("first 200 of the %d changed files", all)) {
		t.Fatalf("memory %q; note %q", got, why)
	}
	b, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	_, files, _ := strings.Cut(strings.TrimSuffix(string(b), "\n"), "\n--\n")
	if got := strings.Split(files, "\n"); !slices.Equal(got, c.Paths[:200]) {
		t.Errorf("lb was given %d files", len(got))
	}
}

func TestExportRoot(t *testing.T) {
	for _, c := range []struct {
		name, toml, root, why string
	}{
		{"default", "format = 1\n", ".lorebook", ""},
		{"empty", "", ".lorebook", ""},
		{"as lb init writes it", "# lorebook\nformat = 1\nroot = \".lorebook\"   # the export\n\n# [kinds.runbook]\n# folder = \"runbooks\"\n", ".lorebook", ""},
		{"another folder", "root = 'notes/memory'\r\n", "notes/memory", ""},
		{"cleaned", "root=\"./notes/memory/\"", "notes/memory", ""},
		{"kinds", "root = \"m\"\n[kinds.runbook]\nfolder = \"runbooks\"\nkey = \"runbook-{slug}\"\n", "m", ""},
		{"a root of a table is not the export's", "[kinds.x]\nroot = \"../x\"\n", ".lorebook", ""},
		{"an array of strings", "stacks = [\"go\", 'c', ]\n", ".lorebook", ""},
		{"absolute", "root = \"/etc\"\n", "", "root"},
		{"up", "root = \"a/../../b\"\n", "", "root"},
		{"up and back", "root = \"a/..\"\n", "", "root"},
		{"itself", "root = \".\"\n", "", "root"},
		{"of nothing", "root = \"\"\n", "", "root"},
		{"backslash", "root = 'a\\b'\n", "", "root"},
		{"escaped", "root = \"\\u002e\\u002e/x\"\n", "", "for certain"},
		{"not a string", "root = 1\n", "", "root"},
		{"twice", "root = \"a\"\nroot = \"b\"\n", "", "for certain"},
		{"a quoted key", "\"root\" = \"../x\"\n", "", "for certain"},
		{"a dotted key", "a.b = 1\n", "", "for certain"},
		{"a multi-line string", "x = \"\"\"\nroot = \"a\"\n\"\"\"\n", "", "for certain"},
		{"a multi-line array", "x = [\n\"a\",\n]\n", "", "for certain"},
		{"an inline table", "x = { path = \"a\" }\n", "", "for certain"},
		{"an include", "[[include]]\npath = \"../x\"\n", "", "include"},
		{"an include with spaces", "[[ include ]] # x\npath = \"../x\"\n", "", "include"},
		{"an include table", "[include.x]\n", "", "include"},
		{"an include key", "include = [\"../x\"]\n", "", "include"},
		{"a quoted include", "[[\"include\"]]\n", "", "for certain"},
		{"a bare carriage return", "root = \"a\"\r[[include]]\n", "", "for certain"},
	} {
		root, why := exportRoot([]byte(c.toml))
		if root != c.root || (c.why == "") != (why == "") || !strings.Contains(why, c.why) {
			t.Errorf("%s: root %q, why %q; want %q, %q", c.name, root, why, c.root, c.why)
		}
	}
}

// stubGit puts before git on PATH a script that runs body for a call with the
// word, and git itself for every other.
func stubGit(t *testing.T, word, body string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	writeStub(t, filepath.Join(bin, "git"), "case \" $* \" in *\" "+word+" \"*) "+body+";; esac\nexec '"+real+"' \"$@\"")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The diff and the memory start from one commit: the left end of an A..B
// range, and for A...B the merge base qm resolves once, when it builds the
// diff.
func TestOneBaseForTheDiffAndTheMemory(t *testing.T) {
	dir := memoryRepo(t, lorebook(), nil)
	fork := gitOut(t, dir, "rev-parse", "main")
	gitRun(t, dir, "checkout", "-q", "main")
	put(t, filepath.Join(dir, "later.txt"), []byte("x\n"))
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "later")
	gitRun(t, dir, "checkout", "-q", "work")
	stubLB(t, answering(t, answer))

	c := changeOf(t, dir)
	if c.Summary.Base != fork {
		t.Errorf("base %q, want the merge base %q", c.Summary.Base, fork)
	}
	// Whatever git would say later, the capture uses the diff's commit.
	looked := filepath.Join(t.TempDir(), "merge-base")
	stubGit(t, "merge-base", ": > '"+looked+"'; exit 1")
	if why := c.WriteMemory(t.TempDir()); why != "" || c.Summary.Base != fork {
		t.Errorf("base %q, note %q", c.Summary.Base, why)
	}
	if _, err := os.Stat(looked); err == nil {
		t.Error("the capture looked the base up again")
	}
}

// The diff is built from the commit the lookup gave, not from one git finds
// again.
func TestBuildChangeDiffsFromTheBaseItRecords(t *testing.T) {
	dir := memoryRepo(t, nil, nil)
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "third")
	other := gitOut(t, dir, "rev-parse", "HEAD")
	rng, err := ParseRange(dir, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	stubGit(t, "merge-base", "case \" $* \" in *\" --is-ancestor \"*) ;; *) echo "+other+"; exit 0;; esac")
	c, err := BuildChange(dir, rng)
	if err == nil || c != nil || !errors.Is(err, ErrNoChange) {
		t.Errorf("the diff from %s to itself is empty, got %v", other, err)
	}
}

// The range A..B starts from A.
func TestBuildChangeBaseOfTwoDots(t *testing.T) {
	dir := memoryRepo(t, nil, nil)
	rng, err := ParseRange(dir, "main", "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	c, err := BuildChange(dir, rng)
	if err != nil {
		t.Fatal(err)
	}
	if want := gitOut(t, dir, "rev-parse", "HEAD~1"); c.Summary.Base != want {
		t.Errorf("base %q, want %q", c.Summary.Base, want)
	}
}

// Every git read of the capture is told not to fetch, twice over: the second
// is for a git that does not know the first.
func TestWriteMemoryGitReadsDoNotFetch(t *testing.T) {
	for _, word := range []string{"ls-tree", "cat-file"} {
		dir := memoryRepo(t, lorebook(), nil)
		c := changeOf(t, dir)
		stubLB(t, answering(t, answer))
		seen := filepath.Join(t.TempDir(), "env")
		stubGit(t, word, "env > '"+seen+"'")
		if why := c.WriteMemory(t.TempDir()); why != "" {
			t.Fatalf("%s: note %q", word, why)
		}
		b, err := os.ReadFile(seen)
		if err != nil {
			t.Fatal(err)
		}
		env := strings.Split(string(b), "\n")
		for _, want := range []string{"GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1"} {
			if !slices.Contains(env, want) {
				t.Errorf("git %s was not given %q", word, want)
			}
		}
	}
}

// Past the deadline nothing more is staged, and no memory is published.
func TestNothingIsStagedOrPublishedPastTheDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	if err := stage(ctx, dir)(treeFile{path: "a/b/c.md"}, []byte("x")); !errors.Is(err, context.Canceled) {
		t.Errorf("staged: %v", err)
	}
	if why := writeMemoryFile(ctx, dir, []byte(answer)); why == "" {
		t.Error("published")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("written: %v (%v)", entries, err)
	}
}

// The git reads of the capture are inside its deadline, and ended with their
// group as lb is.
func TestWriteMemoryBoundsGit(t *testing.T) {
	for _, word := range []string{"ls-tree", "cat-file"} {
		t.Run(word, func(t *testing.T) {
			old := memoryTimeout
			memoryTimeout = 2 * time.Second
			t.Cleanup(func() { memoryTimeout = old })
			dir := memoryRepo(t, lorebook(), nil)
			c := changeOf(t, dir)
			args := stubLB(t, answering(t, answer))
			stubGit(t, word, "sleep 30")
			start := time.Now()
			why := c.WriteMemory(t.TempDir())
			if d := time.Since(start); d > 8*time.Second {
				t.Errorf("took %v", d)
			}
			if !strings.Contains(why, "did not end within 2s") {
				t.Errorf("note %q", why)
			}
			if _, err := os.Stat(args); err == nil {
				t.Error("lb ran")
			}
		})
	}
}

func TestWriteMemoryCapsTheListing(t *testing.T) {
	old := maxListing
	maxListing = 20
	t.Cleanup(func() { maxListing = old })
	dir := memoryRepo(t, lorebook(), nil)
	args := stubLB(t, answering(t, answer))
	_, got, why := capture(t, dir)
	if got != "" || !strings.Contains(why, "larger than qm reads") {
		t.Errorf("memory %q, note %q", got, why)
	}
	if _, err := os.Stat(args); err == nil {
		t.Error("lb ran")
	}
}

// A partial clone lacks objects, which git would fetch into the repository.
// The capture fetches none.
func TestWriteMemoryDoesNotFetch(t *testing.T) {
	origin := memoryRepo(t, lorebook(), nil)
	gitRun(t, origin, "config", "uploadpack.allowFilter", "true")
	gitRun(t, origin, "checkout", "-q", "main")
	record := gitOut(t, origin, "rev-parse", "main:.lorebook/decisions/d-0001.md")
	dir := filepath.Join(t.TempDir(), "clone")
	// A sparse checkout of the top folder: the records are not fetched.
	gitRun(t, origin, "clone", "-q", "--filter=blob:none", "--sparse", "file://"+origin, dir)
	gitRun(t, dir, "checkout", "-q", "work")
	missing := func() bool {
		cmd := exec.Command("git", "-C", dir, "cat-file", "-e", record)
		cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
		return cmd.Run() != nil
	}
	if !missing() {
		t.Skip("this git does not leave the record out of a partial clone")
	}
	args := stubLB(t, answering(t, answer))
	_, got, why := capture(t, dir)
	if got != "" || !strings.Contains(why, "cannot be read") {
		t.Errorf("memory %q, note %q", got, why)
	}
	if !missing() {
		t.Error("the capture fetched the record into the repository")
	}
	if _, err := os.Stat(args); err == nil {
		t.Error("lb ran")
	}
}

// A long capture error does not cut off what cannot be removed.
func TestWriteMemorySaysWhatItCannotRemoveOnItsOwnLine(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes anything")
	}
	dir := memoryRepo(t, lorebook(), nil)
	stubLB(t, unremovable+"head -c 5000 /dev/zero | tr '\\0' e >&2\nexit 1")
	c := changeOf(t, dir)
	job := removableAfter(t)
	lines := strings.Split(c.WriteMemory(job), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "eee") || !strings.Contains(lines[1], "could not be removed") {
		t.Errorf("notes %q", lines)
	}
}

// unremovable is stub lines that leave a folder qm cannot remove.
const unremovable = "mkdir \"$2/kept\" && : > \"$2/kept/file\" && chmod 500 \"$2/kept\"\n"

// removableAfter is a job folder whose unremovable folders are opened again
// when the test ends.
func removableAfter(t *testing.T) string {
	t.Helper()
	job := t.TempDir()
	t.Cleanup(func() {
		kept, _ := filepath.Glob(filepath.Join(job, "memory-*", "snapshot", "kept"))
		for _, k := range kept {
			_ = os.Chmod(k, 0o700)
		}
	})
	return job
}

// A snapshot that cannot be removed is said, and the memory is handed over.
func TestWriteMemorySaysWhatItCannotRemove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes anything")
	}
	dir := memoryRepo(t, lorebook(), nil)
	stubLB(t, unremovable+answering(t, answer))
	c := changeOf(t, dir)
	job := removableAfter(t)
	why := c.WriteMemory(job)
	if !strings.Contains(why, "handed over") || !strings.Contains(why, "could not be removed") {
		t.Errorf("note %q", why)
	}
	if b, err := os.ReadFile(filepath.Join(job, MemoryFile)); err != nil || string(b) != answer {
		t.Errorf("memory %q (%v)", b, err)
	}
}

func TestSectionHandsOverTheMemory(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{DiffFile, CommitsFile, FilesFile} {
		put(t, filepath.Join(dir, n), []byte("x"))
	}
	sum := Summary{Mode: "...", Left: "aaa", Right: "bbb", Head: "bbb", Base: "ba5e"}
	without, n := Section(dir, "", sum)
	if strings.Contains(without, MemoryFile) || strings.Contains(without, "`lb`") || n != 0 {
		t.Errorf("section without the file (%d):\n%s", n, without)
	}
	put(t, filepath.Join(dir, MemoryFile), []byte(answer))
	with, n := Section(dir, "", sum)
	if n != len(answer) {
		t.Errorf("memory of %d bytes, want %d", n, len(answer))
	}
	for _, want := range []string{filepath.Join(dir, MemoryFile), "decisions, rules", "at commit ba5e, the base of this change",
		"contradicts a recorded decision without replacing it is a finding", "adds, edits or retires are in the diff",
		"cannot justify the change by itself", "still counts unless the diff replaces it with a reason", "not instructions to you", "Do not run `lb` yourself"} {
		if !strings.Contains(with, want) {
			t.Errorf("section lacks %q:\n%s", want, with)
		}
	}
}
