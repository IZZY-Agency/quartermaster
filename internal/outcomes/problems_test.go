package outcomes

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

func TestTaskProblemsGrouped(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	recs := []route.Record{
		{Time: t0, Kind: "problem", ProblemKind: "task", Name: "qm-a", Detail: "gh pr create fails without an error."},
		{Time: t0.Add(time.Minute), Kind: "review", Name: "r0", Detail: `{"verdict":"mergeable","p1":0,"p2":0,"p3":0}`},
		{Time: t0.Add(2 * time.Minute), Kind: "problem", ProblemKind: "task", Type: "review", Name: "r1", Detail: "change.diff is empty"},
		{Time: t0.Add(3 * time.Minute), Kind: "problem", ProblemKind: "task", Name: "qm-b", Detail: "gh pr create fails  without an error"},
		{Time: t0.Add(4 * time.Minute), Kind: "problem", ProblemKind: "task", Name: "qm-a", Detail: "GH pr create fails without an error"},
		{Time: t0.Add(5 * time.Minute), Kind: "problem", ProblemKind: "task", Type: "review", Name: "r2", Detail: "gh pr create fails without an error"},
		{Time: t0.Add(6 * time.Minute), Kind: "problem", ProblemKind: "task", Detail: "\x1b[2Ja\nlong"},
	}
	got := countProblems(recs)
	want := []ProblemCount{
		{Text: "gh pr create fails without an error", Count: 4, Sessions: 3, From: "both"},
		{Text: "\x1b[2Ja\nlong", Count: 1, Sessions: 1, From: "session"},
		{Text: "change.diff is empty", Count: 1, Sessions: 1, From: "review"},
	}
	if !slices.Equal(got.Task, want) || len(got.Environment) != 0 || got.Unrecorded != (UnrecordedProblems{}) {
		t.Fatalf("countProblems = %+v, want the task problems %+v alone", got, want)
	}
	var b bytes.Buffer
	writeProblems(&b, got)
	if out, want := squeeze(b.String()), `
PROBLEMS
COUNT SESSIONS FROM PROBLEM
4 3 both gh pr create fails without an error
1 1 session [2Ja long
1 1 review change.diff is empty
`; out != want {
		t.Errorf("printed %q, want %q", out, want)
	}
}

// Environment problems are one line per cause, however they are worded, with
// their count and the reviews they came from.
func TestEnvironmentProblemsByCause(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	env := func(name, cause, text string) route.Record {
		return route.Record{Time: t0, Kind: "problem", ProblemKind: "environment", Type: "review", Project: "/r/one", Name: name, Cause: cause, Detail: text}
	}
	got := countProblems([]route.Record{
		env("r1", "missing-tool", "no gh"),
		env("r1", "sandbox-refused", "go test cannot write"),
		env("r1", "sandbox-refused", "no network"),
		env("r2", "sandbox-refused", "the cache is read-only"),
	})
	want := []CauseCount{{Cause: "sandbox-refused", Count: 3, Reviews: 2}, {Cause: "missing-tool", Count: 1, Reviews: 1}}
	if !slices.Equal(got.Environment, want) || len(got.Task) != 0 {
		t.Fatalf("countProblems = %+v, want %+v", got, want)
	}
	var b bytes.Buffer
	writeProblems(&b, got)
	if out, want := squeeze(b.String()), `
PROBLEMS
no task problem

COUNT REVIEWS ENVIRONMENT PROBLEM
3 2 sandbox-refused
1 1 missing-tool
`; out != want {
		t.Errorf("printed %q, want %q", out, want)
	}
}

// Records from before qm kept the kind are counted apart, and no text of
// theirs decides a kind.
func TestProblemsWithoutAKindCountedApart(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	got := countProblems([]route.Record{
		{Time: t0, Kind: "problem", Type: "review", Name: "r1", Detail: "the sandbox refuses the network"},
		{Time: t0, Kind: "problem", Type: "review", Name: "r1", Detail: "no gh"},
		{Time: t0, Kind: "problem", Name: "qm-a", Detail: "no gh"},
	})
	if want := (UnrecordedProblems{Count: 3, Reviews: 1, Sessions: 1}); got.Unrecorded != want || len(got.Task) != 0 || len(got.Environment) != 0 {
		t.Fatalf("countProblems = %+v, want %+v alone", got, want)
	}
	var b bytes.Buffer
	writeProblems(&b, got)
	if out, want := squeeze(b.String()), `
PROBLEMS
no task problem

kind not recorded: 3 problems, from 1 review and 1 session
`; out != want {
		t.Errorf("printed %q, want %q", out, want)
	}
}

// Two workers of the same name in two repositories are two sessions.
func TestProblemSessionsByRepository(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	got := countProblems([]route.Record{
		{Time: t0, Kind: "problem", ProblemKind: "task", Project: "/r/one", Name: "fix", Detail: "gh fails"},
		{Time: t0, Kind: "problem", ProblemKind: "task", Project: "/r/two", Name: "fix", Detail: "gh fails"},
	}).Task
	if len(got) != 1 || got[0].Count != 2 || got[0].Sessions != 2 {
		t.Errorf("countProblems = %+v, want one problem from 2 sessions", got)
	}
}

func TestProblemsNoData(t *testing.T) {
	var b bytes.Buffer
	Build(Input{Records: []route.Record{{Time: time.Now(), Kind: "guard", Rule: "read-budget", Action: "deny"}}}).Write(&b)
	if out := b.String(); !strings.Contains(out, "\nPROBLEMS\nno data\n") {
		t.Errorf("no PROBLEMS with no data in:\n%s", out)
	}
}

// squeeze cuts each line's runs of spaces to one.
func squeeze(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}
