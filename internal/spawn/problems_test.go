package spawn

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/limits"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// The schema both reviewers get has a problems list of strings, required as
// Codex's strict schemas want every property to be.
func TestFindingsSchemaHasProblems(t *testing.T) {
	var s struct {
		Required   []string `json:"required"`
		Additional *bool    `json:"additionalProperties"`
		Properties map[string]struct {
			Type  string `json:"type"`
			Items struct {
				Type string `json:"type"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(FindingsSchema, &s); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Properties["problems"]
	if !ok || p.Type != "array" || p.Items.Type != "string" {
		t.Errorf("problems property %+v (present %v), want an array of strings", p, ok)
	}
	if !slices.Contains(s.Required, "problems") || len(s.Required) != len(s.Properties) {
		t.Errorf("required %q: every property must be required", s.Required)
	}
	if s.Additional == nil || *s.Additional {
		t.Error("the top level must forbid other fields")
	}
}

func TestFindingsProblems(t *testing.T) {
	f, err := ParseFindings([]byte(`{"verdict":"mergeable","findings":[],"problems":["  the diff file\nis empty ", "", "gh fails without an error"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"the diff file is empty", "gh fails without an error"}; !slices.Equal(f.Problems, want) {
		t.Errorf("problems %q, want %q", f.Problems, want)
	}
	// A reply without the list has none: a reviewer that leaves out an empty
	// list has still reviewed.
	if f, err := ParseFindings([]byte(cleanFindings)); err != nil || f.Problems != nil {
		t.Errorf("no problems field: %+v, %v", f, err)
	}
	long := strings.Repeat("x", 2000)
	if f, err := ParseFindings([]byte(`{"verdict":"mergeable","findings":[],"problems":["` + long + `"]}`)); err != nil || len([]rune(f.Problems[0])) > 500 {
		t.Errorf("a long problem is kept at %d characters (%v), want at most 500", len([]rune(f.Problems[0])), err)
	}
	// The same problem twice in one reply is one problem.
	if f, err := ParseFindings([]byte(`{"verdict":"mergeable","findings":[],"problems":["gh fails", " gh  fails"]}`)); err != nil || !slices.Equal(f.Problems, []string{"gh fails"}) {
		t.Errorf("a repeated problem: %q, %v", f.Problems, err)
	}
	for name, bad := range map[string]string{
		"problems null":       `{"verdict":"mergeable","findings":[],"problems":null}`,
		"problems not a list": `{"verdict":"mergeable","findings":[],"problems":"x"}`,
		"problem not text":    `{"verdict":"mergeable","findings":[],"problems":[7]}`,
		"problem null":        `{"verdict":"mergeable","findings":[],"problems":[null]}`,
	} {
		if _, err := ParseFindings([]byte(bad)); err == nil {
			t.Errorf("%s: accepted %s", name, bad)
		}
	}
}

// A reviewer's problems are kept in findings.json, counted on the review
// record and logged one record each, tied to the spawner's project, and the
// section after the prompt asks for them.
func TestReviewProblemsLogged(t *testing.T) {
	reviewHermetic(t)
	d := reviewDecision(t, 1, limits.CodexState{Reason: "codex not installed"})
	repo := t.TempDir()
	dir, err := NewReviewJob(ReviewJob{Repo: repo, Decision: d, UpProject: "p1",
		Record: route.Record{Project: repo, Branch: "feature", Round: 1}}, []byte("Review the notes file.\n"), testChange())
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	reply := `{"verdict":"mergeable","findings":[],"problems":["change.diff is empty","go test hangs without output"]}`
	if err := (ReviewRunner{Claude: fakeClaude(t, out, reply)}).Run(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	stdin, err := os.ReadFile(filepath.Join(out, "stdin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stdin), "name each such thing in `problems`") {
		t.Errorf("the prompt does not ask for problems:\n%s", stdin)
	}
	b, err := os.ReadFile(filepath.Join(dir, "findings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if f, err := ParseFindings(b); err != nil || len(f.Problems) != 2 {
		t.Errorf("findings.json: %+v, %v", f, err)
	}
	var review []route.Record
	var problems []route.Record
	for _, r := range loggedReviews(t) {
		switch r.Kind {
		case "review":
			review = append(review, r)
		case "problem":
			problems = append(problems, r)
		}
	}
	if want := `{"verdict":"mergeable","p1":0,"p2":0,"p3":0,"problems":2}`; len(review) != 1 || review[0].Detail != want {
		t.Errorf("review records %+v, want one with detail %s", review, want)
	}
	id := filepath.Base(dir)
	if len(problems) != 2 {
		t.Fatalf("problem records %+v, want two", problems)
	}
	for i, text := range []string{"change.diff is empty", "go test hangs without output"} {
		r := problems[i]
		if r.Type != "review" || r.Name != id || r.Detail != text || r.UpProject != "p1" || r.Project != repo ||
			r.Branch != "feature" || r.Time.IsZero() || r.Round != 0 || r.Decision != nil {
			t.Errorf("problem record %d: %+v", i, r)
		}
	}
}

// A review without problems logs none, and its record's detail is unchanged.
func TestReviewWithoutProblemsLogsNone(t *testing.T) {
	reviewHermetic(t)
	dir := newJob(t, reviewDecision(t, 1, limits.CodexState{}), 1)
	if err := (ReviewRunner{Claude: fakeClaude(t, t.TempDir(), cleanFindings)}).Run(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, r := range loggedReviews(t) {
		if r.Kind == "problem" || (r.Kind == "review" && strings.Contains(r.Detail, "problems")) {
			t.Errorf("record %+v for a review without problems", r)
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, "findings.json"))
	if strings.Contains(string(b), "problems") {
		t.Errorf("findings.json names problems: %s", b)
	}
}
