package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/problem"
	"github.com/IZZY-Agency/quartermaster/internal/reviewin"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// problemHermetic is routeHermetic in a repository on branch feature, as a
// worker named qm-alpha of project p1 in Claude session s1.
func problemHermetic(t *testing.T) (repo string) {
	t.Helper()
	routeHermetic(t)
	repo = routeRepo(t)
	oldWD := upWorkDir
	upWorkDir = func() (string, error) { return filepath.Join(repo, "."), nil }
	t.Cleanup(func() { upWorkDir = oldWD })
	t.Setenv("QM_SESSION_NAME", "qm-alpha")
	t.Setenv("QM_PROJECT_ID", "p1")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	return repo
}

func problemRun(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(append([]string{"problem"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

// problemsLogged is the problem records of the decision log.
func problemsLogged(t *testing.T) []route.Record {
	t.Helper()
	var out []route.Record
	for _, r := range routeLogged(t) {
		if r.Kind == problem.Kind {
			out = append(out, r)
		}
	}
	return out
}

func TestProblemRecorded(t *testing.T) {
	repo := problemHermetic(t)
	code, out, errOut := problemRun("gh pr create\n  fails without an error")
	if code != 0 || out != problemReply+"\n" || errOut != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	recs := problemsLogged(t)
	if len(recs) != 1 {
		t.Fatalf("records %+v, want one", recs)
	}
	top, _, err := reviewin.Repo(repo)
	if err != nil {
		t.Fatal(err)
	}
	r := recs[0]
	// No session id: qm report and its baseline take a record's session for a
	// coordinator's.
	if r.Detail != "gh pr create fails without an error" || r.Name != "qm-alpha" || r.UpProject != "p1" || r.Session != "" ||
		r.Project != top || r.Branch != "feature" || r.Type != "" || r.Time.IsZero() || r.Decision != nil {
		t.Errorf("record %+v", r)
	}
}

// Every word after problem is the text, and the reply is the same line
// for any session: a coordinator without a worker's name, outside a project.
func TestProblemWordsAndSameReply(t *testing.T) {
	problemHermetic(t)
	t.Setenv("QM_SESSION_NAME", "")
	t.Setenv("QM_PROJECT_ID", "")
	code, out, _ := problemRun("--", "the", "brief names a file that is missing")
	if code != 0 || out != problemReply+"\n" {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
	recs := problemsLogged(t)
	if len(recs) != 1 || recs[0].Detail != "the brief names a file that is missing" || recs[0].Name != "" || recs[0].Session != "" || recs[0].ClaudeSession != "" {
		t.Errorf("records %+v", recs)
	}
	if !strings.Contains(problemReply, "recorded") || !strings.Contains(problemReply, "only when you are blocked") {
		t.Errorf("the reply does not say the problem is recorded and what to do next: %q", problemReply)
	}
}

// A worker whose folder is gone still records its problem, tied to its
// project.
func TestProblemWithoutAFolder(t *testing.T) {
	problemHermetic(t)
	upWorkDir = func() (string, error) { return "", errors.New("getwd: no such file or directory") }
	if code, out, errOut := problemRun("the worktree is gone"); code != 0 || out != problemReply+"\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if recs := problemsLogged(t); len(recs) != 1 || recs[0].UpProject != "p1" || recs[0].Name != "qm-alpha" {
		t.Errorf("records %+v", recs)
	}
}

func TestProblemRefused(t *testing.T) {
	problemHermetic(t)
	for name, args := range map[string][]string{
		"no text":    nil,
		"blank text": {" \n "},
		"a flag":     {"-x", "gh fails"},
		"too long":   {strings.Repeat("a", problem.MaxLen+1)},
		"controls":   {"\x1b\x07"},
	} {
		code, out, errOut := problemRun(args...)
		if code != 2 || out != "" || !strings.Contains(errOut, "qm problem") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", name, code, out, errOut)
		}
	}
	if code, _, errOut := problemRun(strings.Repeat("a", problem.MaxLen+1)); code != 2 || !strings.Contains(errOut, "500") {
		t.Errorf("a long text: exit %d, stderr %q does not name the limit", code, errOut)
	}
	if recs := problemsLogged(t); len(recs) != 0 {
		t.Errorf("a refused problem was recorded: %+v", recs)
	}
}

func TestProblemHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		code, out, _ := problemRun(arg)
		if code != 0 {
			t.Fatalf("%s: exit %d", arg, code)
		}
		for _, want := range []string{"usage:", "qm problem TEXT", "what is broken", "no secret value", "no file contents", "qm report", "qm watch"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: help lacks %q:\n%s", arg, want, out)
			}
		}
	}
	var out, errb bytes.Buffer
	run([]string{"help"}, &out, &errb)
	if !strings.Contains(out.String()+errb.String(), "problem") {
		t.Errorf("qm help does not list problem:\n%s", out.String()+errb.String())
	}
	out.Reset()
	run([]string{"watch", "--help"}, &out, &errb)
	if !strings.Contains(out.String(), "qm problem") || !strings.Contains(out.String(), "reported a problem") {
		t.Errorf("qm watch --help does not describe problems:\n%s", out.String())
	}
}

// A review whose reviewer reported problems and found nothing is not a
// clean review, and says so; the problems are tied to the spawner's project.
func TestSpawnReviewProblemsAreNotClean(t *testing.T) {
	spawnHermetic(t, `{"verdict":"mergeable","findings":[],"problems":["change.diff is empty"]}`)
	t.Setenv("QM_PROJECT_ID", "p1")
	repo := routeRepo(t)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check the notes file.\n")
	code, out, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, `"problems": [`) || !strings.Contains(out, "not a clean review") {
		t.Errorf("output does not print the problems or say the review is not clean:\n%s", out)
	}
	recs := problemsLogged(t)
	if len(recs) != 1 || recs[0].Type != problem.FromReview || recs[0].UpProject != "p1" || recs[0].Detail != "change.diff is empty" {
		t.Errorf("problem records %+v", recs)
	}

	// With findings, the problems are named, and nothing calls it clean.
	spawnHermetic(t, `{"verdict":"not-mergeable","findings":[{"severity":"P1","file":"notes.txt","line":2,"scenario":"s","fix":"f"}],"problems":["go vet fails"]}`)
	code, out, errOut = spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, "the reviewer also reported 1 problem") || strings.Contains(out, "not a clean review") {
		t.Errorf("output with findings and a problem:\n%s", out)
	}
}

// The watch's snapshot holds the project's problem records, with no worker
// to show as well.
func TestWatchSnapshotHasTheProjectsProblems(t *testing.T) {
	problemHermetic(t)
	if code, _, errOut := problemRun("the brief names a missing file"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	t.Setenv("QM_PROJECT_ID", "p2")
	if code, _, errOut := problemRun("another project's"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	s, err := readWorkersOf(up.Project{ID: "p1"}, time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Problems) != 1 || s.Problems[0].Text != "the brief names a missing file" || s.Problems[0].Name != "qm-alpha" || len(s.Rows) != 0 {
		t.Errorf("snapshot %+v", s)
	}
}

// qm report shows the problems of the days --since selects, the same one
// grouped, and no data where none is recorded.
func TestReportProblems(t *testing.T) {
	hermetic(t)
	if out := squeezed(t); !strings.Contains(out, "\nPROBLEMS\nno data\n") {
		t.Errorf("an empty log:\n%s", out)
	}
	put(t, decisionLog(), `{"time":"2026-11-20T10:00:00Z","kind":"problem","name":"qm-a","detail":"the old one"}
{"time":"2026-12-01T10:00:00Z","kind":"problem","name":"qm-a","detail":"gh fails without an error"}
{"time":"2026-12-02T10:00:00Z","kind":"problem","name":"qm-b","detail":"gh fails without an error."}
{"time":"2026-12-03T10:00:00Z","kind":"problem","type":"review","name":"r1","detail":"change.diff is empty"}
`)
	out := squeezed(t)
	for _, want := range []string{"COUNT SESSIONS FROM PROBLEM", "2 2 session gh fails without an error.", "1 1 review change.diff is empty", "1 1 session the old one"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if out := squeezed(t, "--since", "2026-11-25"); strings.Contains(out, "the old one") || !strings.Contains(out, "2 2 session gh fails") {
		t.Errorf("--since 2026-11-25:\n%s", out)
	}
	if out := squeezed(t, "--since", "2026-12-05"); !strings.Contains(out, "\nPROBLEMS\nno data\n") {
		t.Errorf("--since after every problem:\n%s", out)
	}
	if out := squeezed(t, "--help"); !strings.Contains(out, "PROBLEMS:") || !strings.Contains(out, "qm problem") {
		t.Errorf("help does not describe PROBLEMS:\n%s", out)
	}
}

// A clean review says nothing about problems.
func TestSpawnReviewCleanHasNoProblemLine(t *testing.T) {
	spawnHermetic(t, `{"verdict":"mergeable","findings":[]}`)
	repo := routeRepo(t)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check the notes file.\n")
	code, out, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if strings.Contains(out, "problem") {
		t.Errorf("a clean review names problems:\n%s", out)
	}
}
