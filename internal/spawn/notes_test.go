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
)

// The schema has a notes list of strings that says what goes there. It is
// required, as Codex's strict schemas want every property to be; a reviewer
// with nothing to note leaves it empty.
func TestFindingsSchemaHasNotes(t *testing.T) {
	var s struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type        string `json:"type"`
			Description string `json:"description"`
			Items       struct {
				Type string `json:"type"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(FindingsSchema, &s); err != nil {
		t.Fatal(err)
	}
	n, ok := s.Properties["notes"]
	if !ok || n.Type != "array" || n.Items.Type != "string" || !slices.Contains(s.Required, "notes") {
		t.Errorf("notes property %+v (present %v, required %q), want a required array of strings", n, ok, s.Required)
	}
	for _, want := range []string{"answers the prompt asked for", "found clean"} {
		if !strings.Contains(n.Description, want) {
			t.Errorf("the description of notes %q lacks %q", n.Description, want)
		}
	}
}

func TestFindingsNotes(t *testing.T) {
	parse := func(notes string) (Findings, error) {
		return ParseFindings([]byte(`{"verdict":"mergeable","findings":[],"notes":` + notes + `}`))
	}
	long := strings.Repeat("x", 2000)
	f, err := parse(`[" point 1 is fine ", "", "` + long + `"]`)
	if want := []string{"point 1 is fine", long}; err != nil || !slices.Equal(f.Notes, want) || f.Problems != nil {
		t.Errorf("notes %q, problems %+v, %v; want the notes %q, uncut", f.Notes, f.Problems, err, want)
	}
	if f, err := parse(`[]`); err != nil || f.Notes != nil {
		t.Errorf("no notes: %+v, %v", f, err)
	}
	// A findings file from before the field.
	if f, err := ParseFindings([]byte(`{"verdict":"mergeable","findings":[],"problems":[]}`)); err != nil || f.Notes != nil {
		t.Errorf("no notes field: %+v, %v", f, err)
	}
	for _, bad := range []string{`null`, `"x"`, `[7]`, `[null]`} {
		if _, err := parse(bad); err == nil {
			t.Errorf("accepted notes %s", bad)
		}
	}
}

// Notes are kept in findings.json and nowhere else: no problem record, and
// the review record's detail is that of a review without them.
func TestReviewNotesAreNotLogged(t *testing.T) {
	reviewHermetic(t)
	dir := newJob(t, reviewDecision(t, 1, limits.CodexState{}), 1)
	out := t.TempDir()
	reply := `{"verdict":"mergeable","findings":[],"problems":[],"notes":["the migration is fine"]}`
	if err := (ReviewRunner{Claude: fakeClaude(t, out, reply)}).Run(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	stdin, err := os.ReadFile(filepath.Join(out, "stdin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stdin), "go in `notes`") {
		t.Errorf("the prompt does not say what goes in notes:\n%s", stdin)
	}
	b, err := os.ReadFile(filepath.Join(dir, "findings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if f, err := ParseFindings(b); err != nil || !slices.Equal(f.Notes, []string{"the migration is fine"}) {
		t.Errorf("findings.json: %+v, %v", f, err)
	}
	recs := loggedReviews(t)
	if len(recs) != 1 || recs[0].Kind != "review" || recs[0].Detail != `{"verdict":"mergeable","p1":0,"p2":0,"p3":0}` {
		t.Errorf("records %+v, want the review's alone, without its notes", recs)
	}
}
