package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const memoryAnswer = "# Memory · areas core\n\n## Decisions\nd-0001#1 The notes file stays short.\n"

// memoryRepo is routeRepo, with a memory at the base of its branch when
// lorebook, and a stub lb on PATH that answers with memoryAnswer; ran is the
// file the stub leaves when it is run.
func memoryRepo(t *testing.T, lorebook bool) (repo, ran string) {
	t.Helper()
	repo = routeRepo(t)
	if lorebook {
		routeGit(t, repo, "checkout", "-q", "main")
		routeFile(t, repo, "lorebook.toml", "format = 1\n")
		if err := os.MkdirAll(filepath.Join(repo, ".lorebook"), 0o700); err != nil {
			t.Fatal(err)
		}
		routeFile(t, repo, ".lorebook/record.md", "a record\n")
		routeGit(t, repo, "add", "-A")
		routeGit(t, repo, "commit", "-q", "-m", "memory")
		routeGit(t, repo, "checkout", "-q", "feature")
		routeGit(t, repo, "merge", "-q", "--no-edit", "main")
	}
	bin := t.TempDir()
	ran = filepath.Join(t.TempDir(), "ran")
	answer := routeFile(t, t.TempDir(), "answer.md", memoryAnswer)
	script := "#!/bin/sh\n: > '" + ran + "'\ncat '" + answer + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "lb"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return repo, ran
}

func TestSpawnReviewHandsTheMemoryToTheReviewer(t *testing.T) {
	argsFile := spawnHermetic(t, oneP1)
	repo, _ := memoryRepo(t, true)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	if code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	job := onlyJob(t)
	file := filepath.Join(job, "memory.md")
	if b, err := os.ReadFile(file); err != nil || string(b) != memoryAnswer {
		t.Errorf("memory.md (%v): %q", err, b)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("memory.md: %v, %v, want 0600", fi, err)
	}
	stdin, err := os.ReadFile(filepath.Join(filepath.Dir(argsFile), "stdin.txt"))
	base, gerr := exec.Command("git", "-C", repo, "rev-parse", "main").Output()
	if err != nil || gerr != nil || !strings.Contains(string(stdin), file) || !strings.Contains(string(stdin), "at commit "+strings.TrimSpace(string(base))+", the base of this change") {
		t.Errorf("reviewer prompt (%v, %v):\n%s", err, gerr, stdin)
	}
	if entries, err := os.ReadDir(job); err != nil || slices.ContainsFunc(entries, os.DirEntry.IsDir) {
		t.Errorf("a folder stays in the job folder: %v (%v)", entries, err)
	}
	recs := routeLogged(t)
	if len(recs) != 1 || recs[0].Kind != "review" || recs[0].MemoryBytes != len(memoryAnswer) {
		t.Errorf("records %+v, want memory_bytes %d", recs, len(memoryAnswer))
	}
}

func TestSpawnReviewWithoutMemory(t *testing.T) {
	for _, c := range []struct {
		name, config, note string
		lorebook           bool
	}{
		{"switched off", `{"review":{"memory":false}}`, "review.memory is false", true},
		{"no memory at the base", `{}`, "no project memory at the base of this change", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			argsFile := spawnHermetic(t, oneP1)
			writeConfig(t, c.config)
			repo, ran := memoryRepo(t, c.lorebook)
			prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
			code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			job := onlyJob(t)
			if _, err := os.Stat(filepath.Join(job, "memory.md")); err == nil {
				t.Error("memory.md was written")
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("lb was run")
			}
			if stdin, err := os.ReadFile(filepath.Join(filepath.Dir(argsFile), "stdin.txt")); err != nil || strings.Contains(string(stdin), "memory.md") {
				t.Errorf("reviewer prompt (%v):\n%s", err, stdin)
			}
			if b, err := os.ReadFile(filepath.Join(job, "log")); err != nil || !strings.Contains(string(b), c.note) {
				t.Errorf("job log (%v) lacks %q:\n%s", err, c.note, b)
			}
			recs := routeLogged(t)
			if len(recs) != 1 || recs[0].MemoryBytes != 0 {
				t.Errorf("records %+v", recs)
			}
		})
	}
}

// The size is that of the file a reviewer's prompt named: none when no
// reviewer starts.
func TestSpawnReviewNoReviewerNoMemoryBytes(t *testing.T) {
	spawnHermetic(t, oneP1)
	repo, _ := memoryRepo(t, true)
	gone := filepath.Join(t.TempDir(), "claude")
	claudeLook = func(string) (string, error) { return gone, nil }
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	recs := routeLogged(t)
	if len(recs) != 1 || recs[0].Kind != "error" || recs[0].MemoryBytes != 0 {
		t.Errorf("records %+v", recs)
	}
}

// A memory file that cannot be written is left out, and the reviewer starts.
func TestSpawnReviewRunsWhenTheMemoryCannotBeWritten(t *testing.T) {
	argsFile := spawnHermetic(t, oneP1)
	repo, ran := memoryRepo(t, true)
	lb, err := exec.LookPath("lb")
	if err != nil {
		t.Fatal(err)
	}
	// lb runs in <job>/memory-*/snapshot: it puts a folder where the file goes.
	script := "#!/bin/sh\nmkdir -p \"$2/../../memory.md/in-the-way\"\n: > '" + ran + "'\necho '# Memory'\necho a record\n"
	if err := os.WriteFile(lb, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	code, out, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 0 || !strings.Contains(out, `"severity": "P1"`) {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("lb was not run")
	}
	if stdin, err := os.ReadFile(filepath.Join(filepath.Dir(argsFile), "stdin.txt")); err != nil || strings.Contains(string(stdin), "memory.md") {
		t.Errorf("reviewer prompt (%v):\n%s", err, stdin)
	}
	if b, err := os.ReadFile(filepath.Join(onlyJob(t), "log")); err != nil || !strings.Contains(string(b), "cannot be written") {
		t.Errorf("job log (%v):\n%s", err, b)
	}
	if recs := routeLogged(t); len(recs) != 1 || recs[0].Kind != "review" || recs[0].MemoryBytes != 0 {
		t.Errorf("records %+v", recs)
	}
}
