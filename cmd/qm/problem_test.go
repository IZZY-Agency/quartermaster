package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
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
		r.Project != top || r.Branch != "feature" || r.Type != "" || r.ProblemKind != problem.Task || r.Cause != "" || r.Time.IsZero() || r.Decision != nil {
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

// What the review's output says of the problems its reviewer reported. A task
// problem and no findings is not a clean review, and it says so. An
// environment problem did not touch the verdict: one line counts them by
// cause.
func TestSpawnReviewSaysItsProblems(t *testing.T) {
	const (
		task    = `{"kind":"task","text":"change.diff is empty"}`
		env     = `{"cause":"sandbox-refused","kind":"environment","text":"no network"},{"cause":"missing-tool","kind":"environment","text":"no gh"},{"cause":"sandbox-refused","kind":"environment","text":"no cache"}`
		finding = `{"severity":"P1","file":"notes.txt","line":2,"scenario":"s","fix":"f"}`
		envLine = ": 3 environment problems, which did not touch the verdict: sandbox-refused 2, missing-tool 1\n"
	)
	for name, c := range map[string]struct {
		findings, problems string
		want, not          []string
		records            int
	}{
		"task, no findings": {"", task, []string{"not a clean review", "reported 1 problem with its task"}, []string{"environment problem"}, 1},
		"task, findings":    {finding, task, []string{"the reviewer also reported 1 problem with its task"}, []string{"not a clean review", "environment problem"}, 1},
		"environment":       {"", env, []string{envLine}, []string{"not a clean review", "with its task"}, 3},
		"both":              {"", task + "," + env, []string{"not a clean review", "reported 1 problem with its task", envLine}, nil, 4},
		"old form":          {"", `"gh fails"`, []string{"not a clean review", "reported 1 problem with its task"}, nil, 1},
	} {
		t.Run(name, func(t *testing.T) {
			spawnHermetic(t, `{"verdict":"mergeable","findings":[`+c.findings+`],"problems":[`+c.problems+`]}`)
			t.Setenv("QM_PROJECT_ID", "p1")
			repo := routeRepo(t)
			prompt := routeFile(t, t.TempDir(), "prompt.md", "Check the notes file.\n")
			code, out, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			for _, want := range append(c.want, `"problems": [`) {
				if !strings.Contains(out, want) {
					t.Errorf("no %q in:\n%s", want, out)
				}
			}
			for _, not := range c.not {
				if strings.Contains(out, not) {
					t.Errorf("%q in:\n%s", not, out)
				}
			}
			recs := problemsLogged(t)
			if len(recs) != c.records {
				t.Fatalf("problem records %+v, want %d", recs, c.records)
			}
			for _, r := range recs {
				if r.Type != problem.FromReview || r.UpProject != "p1" || r.ProblemKind == "" || (r.ProblemKind == problem.Environment) != (r.Cause != "") {
					t.Errorf("problem record %+v", r)
				}
			}
			// The watch wakes for the task problems alone.
			s, err := readWorkersOf(up.Project{ID: "p1"}, time.Minute, 0)
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Count(c.problems, task) + strings.Count(c.problems, `"gh fails"`); len(s.Problems) != want {
				t.Errorf("the watch sees %+v, want %d", s.Problems, want)
			}
		})
	}
}

// The watch's snapshot holds the project's task problems, with no worker to
// show as well; a record from before qm kept the kind is not among them, so
// the first watch after an upgrade does not bring it up.
func TestWatchSnapshotHasTheProjectsProblems(t *testing.T) {
	problemHermetic(t)
	for _, typ := range []string{"", problem.FromReview} {
		if err := declog.Append(route.Record{Time: time.Now(), Kind: problem.Kind, Type: typ, UpProject: "p1", Name: "old", Detail: "from before the upgrade"}); err != nil {
			t.Fatal(err)
		}
	}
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
	put(t, decisionLog(), `{"time":"2026-11-19T10:00:00Z","kind":"problem","type":"review","name":"r0","detail":"from before the kinds"}
{"time":"2026-11-20T10:00:00Z","kind":"problem","problem_kind":"task","name":"qm-a","detail":"the old one"}
{"time":"2026-12-01T10:00:00Z","kind":"problem","problem_kind":"task","name":"qm-a","detail":"gh fails without an error"}
{"time":"2026-12-02T10:00:00Z","kind":"problem","problem_kind":"task","name":"qm-b","detail":"gh fails without an error."}
{"time":"2026-12-03T10:00:00Z","kind":"problem","problem_kind":"task","type":"review","name":"r1","detail":"change.diff is empty"}
{"time":"2026-12-03T10:00:00Z","kind":"problem","problem_kind":"environment","cause":"missing-tool","type":"review","name":"r1","detail":"no gh here"}
`)
	out := squeezed(t)
	for _, want := range []string{"COUNT SESSIONS FROM PROBLEM", "2 2 session gh fails without an error.", "1 1 review change.diff is empty", "1 1 session the old one", "COUNT REVIEWS ENVIRONMENT PROBLEM", "1 1 missing-tool", "kind not recorded: 1 problem, from 1 review"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "from before the kinds") || strings.Contains(out, "no gh here") {
		t.Errorf("a problem without a kind or of the environment is listed by its text:\n%s", out)
	}
	if out := squeezed(t, "--since", "2026-11-25"); strings.Contains(out, "the old one") || strings.Contains(out, "kind not recorded") || !strings.Contains(out, "2 2 session gh fails") {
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

// A review's notes are printed with its result, by --wait and by --status:
// they are no problems, so the review stays clean and nobody is woken.
func TestSpawnReviewPrintsItsNotes(t *testing.T) {
	spawnHermetic(t, `{"verdict":"mergeable","findings":[],"problems":[],"notes":["the locking is fine"]}`)
	t.Setenv("QM_PROJECT_ID", "p1")
	repo := routeRepo(t)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check the notes file.\n")
	code, waited, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	var id string
	for _, r := range routeLogged(t) {
		if r.Kind == "review" {
			id = r.Name
		}
	}
	code, status, errOut := spawnRun(t, "--status", id)
	if code != 0 {
		t.Fatalf("--status %s: exit %d, stderr %q", id, code, errOut)
	}
	for _, out := range []string{waited, status} {
		if !strings.Contains(out, `"notes": [`) || !strings.Contains(out, "the locking is fine") || strings.Contains(out, "problem") || strings.Contains(out, "not a clean review") {
			t.Errorf("output:\n%s", out)
		}
	}
	if recs := problemsLogged(t); len(recs) != 0 {
		t.Errorf("problem records %+v", recs)
	}
	if s, err := readWorkersOf(up.Project{ID: "p1"}, time.Minute, 0); err != nil || len(s.Problems) != 0 {
		t.Errorf("the watch sees %+v, %v", s.Problems, err)
	}
}

// Problem records that cannot be written are named by --wait and --status: no
// watch and no report has them, so this line is where somebody learns it.
func TestSpawnReviewSaysProblemsNotLogged(t *testing.T) {
	spawnHermetic(t, `{"verdict":"mergeable","findings":[],"problems":[{"kind":"task","text":"the branch moved"}]}`)
	repo := routeRepo(t)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check the notes file.\n")
	// Once the review is started, a folder is in the log's place: it takes no
	// record, from root either.
	start := startReview
	startReview = func(id, dir string) (*os.Process, error) {
		if err := errors.Join(os.RemoveAll(decisionLog()), os.MkdirAll(decisionLog(), 0o700)); err != nil {
			t.Error(err)
		}
		return start(id, dir)
	}
	code, waited, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	const line = ": 1 problem record could not be written to the decision log, so qm watch and qm report do not have it; the last error: "
	if !strings.Contains(waited, line) || !strings.Contains(waited, "is a directory") {
		t.Errorf("--wait lacks %q:\n%s", line, waited)
	}
	id, _, _ := strings.Cut(waited[strings.Index(waited, "review ")+len("review "):], " ")
	code, status, errOut := spawnRun(t, "--status", strings.TrimSuffix(id, ":"))
	if code != 0 || !strings.Contains(status, line) || !strings.Contains(status, "the branch moved") {
		t.Errorf("--status %s: exit %d, stderr %q:\n%s", id, code, errOut, status)
	}
}
