package outcomes

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

func TestProblemsGrouped(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	recs := []route.Record{
		{Time: t0, Kind: "problem", Name: "qm-a", Detail: "gh pr create fails without an error."},
		{Time: t0.Add(time.Minute), Kind: "review", Name: "r0", Detail: `{"verdict":"mergeable","p1":0,"p2":0,"p3":0}`},
		{Time: t0.Add(2 * time.Minute), Kind: "problem", Type: "review", Name: "r1", Detail: "change.diff is empty"},
		{Time: t0.Add(3 * time.Minute), Kind: "problem", Name: "qm-b", Detail: "gh pr create fails  without an error"},
		{Time: t0.Add(4 * time.Minute), Kind: "problem", Name: "qm-a", Detail: "GH pr create fails without an error"},
		{Time: t0.Add(5 * time.Minute), Kind: "problem", Type: "review", Name: "r2", Detail: "gh pr create fails without an error"},
		{Time: t0.Add(6 * time.Minute), Kind: "problem", Detail: "\x1b[2Ja\nlong"},
	}
	got := countProblems(recs)
	want := []ProblemCount{
		{Text: "gh pr create fails without an error", Count: 4, Sessions: 3, From: "both"},
		{Text: "\x1b[2Ja\nlong", Count: 1, Sessions: 1, From: "session"},
		{Text: "change.diff is empty", Count: 1, Sessions: 1, From: "review"},
	}
	if len(got) != len(want) {
		t.Fatalf("countProblems = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("problem %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	var b bytes.Buffer
	writeProblems(&b, got)
	out := squeeze(b.String())
	for _, line := range []string{
		"PROBLEMS",
		"COUNT SESSIONS FROM PROBLEM",
		"4 3 both gh pr create fails without an error",
		"1 1 session [2Ja long",
		"1 1 review change.diff is empty",
	} {
		if !strings.Contains(out, line+"\n") {
			t.Errorf("no line %q in:\n%s", line, out)
		}
	}
}

// Two workers of the same name in two repositories are two sessions.
func TestProblemSessionsByRepository(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	got := countProblems([]route.Record{
		{Time: t0, Kind: "problem", Project: "/r/one", Name: "fix", Detail: "gh fails"},
		{Time: t0, Kind: "problem", Project: "/r/two", Name: "fix", Detail: "gh fails"},
	})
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
