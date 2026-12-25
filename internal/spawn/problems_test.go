package spawn

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/limits"
	"github.com/IZZY-Agency/quartermaster/internal/problem"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// problemVariant is one of the forms the schema allows a problem.
type problemVariant struct {
	Type       string   `json:"type"`
	Required   []string `json:"required"`
	Additional *bool    `json:"additionalProperties"`
	Properties map[string]struct {
		Type        string   `json:"type"`
		Description string   `json:"description"`
		Enum        []string `json:"enum"`
	} `json:"properties"`
}

// The schema both reviewers get has a problems list, required as Codex's
// strict schemas want every property to be, whose items are a task problem
// (kind, text) or an environment problem (cause, kind, text): a task problem
// with a cause, or an environment problem without one, has no form. Neither
// has a plain string, on purpose: Codex is held to the schema, and a string
// form would let it leave the kind out again. Only the parser takes a string.
func TestFindingsSchemaHasProblems(t *testing.T) {
	var s struct {
		Required   []string `json:"required"`
		Additional *bool    `json:"additionalProperties"`
		Properties map[string]struct {
			Type  string `json:"type"`
			Items struct {
				AnyOf []problemVariant `json:"anyOf"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(FindingsSchema, &s); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Properties["problems"]
	if !ok || p.Type != "array" || len(p.Items.AnyOf) != 2 {
		t.Fatalf("problems property %+v (present %v), want an array of two forms", p, ok)
	}
	if !slices.Contains(s.Required, "problems") || len(s.Required) != len(s.Properties) {
		t.Errorf("required %q: every property must be required", s.Required)
	}
	if s.Additional == nil || *s.Additional {
		t.Error("the top level must forbid other fields")
	}
	for i, want := range []struct {
		kind     string
		required []string
	}{
		{problem.Task, []string{"kind", "text"}},
		// The cause comes first: strict schemas want the forms of an anyOf
		// told apart by their first key.
		{problem.Environment, []string{"cause", "kind", "text"}},
	} {
		v := p.Items.AnyOf[i]
		if v.Type != "object" || v.Additional == nil || *v.Additional || !slices.Equal(v.Required, want.required) || len(v.Properties) != len(want.required) {
			t.Errorf("form %d: %+v, want an object of exactly %q", i, v, want.required)
		}
		if got := v.Properties["kind"].Enum; !slices.Equal(got, []string{want.kind}) {
			t.Errorf("form %d: kind %q, want %q alone", i, got, want.kind)
		}
	}
	// An environment problem alone leaves a review clean, so a check the
	// verdict needed has to be a task problem: each form says its own rule.
	for i, want := range []string{"the coordinator must act on it, a check the verdict needed and you could not run included", "it prevented no check the verdict needed"} {
		if got := p.Items.AnyOf[i].Properties["kind"].Description; !strings.Contains(got, want) {
			t.Errorf("form %d: kind's description %q lacks its rule %q", i, got, want)
		}
	}
	if got := p.Items.AnyOf[1].Properties["cause"].Enum; !slices.Equal(got, problem.Causes) {
		t.Errorf("causes %q, want %q", got, problem.Causes)
	}
}

func TestFindingsProblems(t *testing.T) {
	parse := func(problems string) ([]problem.Found, error) {
		f, err := ParseFindings([]byte(`{"verdict":"mergeable","findings":[],"problems":` + problems + `}`))
		return f.Problems, err
	}
	noText := []problem.Found{{Kind: "task", Text: "(the reviewer gave no text)"}}
	for name, c := range map[string]struct {
		in   string
		want []problem.Found
	}{
		"both kinds": {`[{"kind":"task","text":"  the brief names\na missing file "},{"cause":"sandbox-refused","kind":"environment","text":"go test cannot write its cache"}]`,
			[]problem.Found{{Kind: "task", Text: "the brief names a missing file"}, {Kind: "environment", Cause: "sandbox-refused", Text: "go test cannot write its cache"}}},
		// The old form says no kind: a task problem, which somebody is told
		// of, as every problem was.
		"plain strings": {`["gh fails"]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		// Something is wrong, though the reviewer did not say what: somebody
		// is told, and the review is not lost for it.
		"empty text":             {`[{"kind":"task","text":" "}]`, noText},
		"empty environment text": {`[{"cause":"other","kind":"environment","text":""}]`, noText},
		"empty string":           {`[" "]`, noText},
		"no text":                {`[{"kind":"task"}]`, noText},
		"null text":              {`[{"kind":"task","text":null}]`, noText},
		// Keys count by their exact spelling: Go matches a struct's fields
		// without regard to case, so a Kind would overwrite the kind.
		"kind and Kind": {`[{"kind":"task","Kind":"environment","text":"gh fails","Text":"x"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		// A key said twice is in doubt: the kind is task, whichever came last,
		// and the first text there is stays.
		"kind twice":               {`[{"kind":"task","kind":"environment","cause":"other","text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"environment twice":        {`[{"kind":"environment","kind":"environment","cause":"other","text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"text twice":               {`[{"kind":"task","text":" ","text":"gh fails","text":"x"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"text twice, one a number": {`[{"kind":"task","text":7,"text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"text twice, none usable":  {`[{"kind":"task","text":7,"text":" "}]`, noText},
		"cause twice":              {`[{"kind":"environment","cause":"missing-tool","cause":"missing-file","text":"gh fails"}]`, []problem.Found{{Kind: "environment", Cause: "other", Text: "gh fails"}}},
		"nested values":            {`[{"kind":{"kind":"environment"},"cause":["x"],"text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"only Kind":                {`[{"Kind":"environment","CAUSE":"other","text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"another field":            {`[{"kind":"task","text":"gh fails","fix":"y"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"kind a number":            {`[{"kind":7,"text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		// Both forms in one list, each with its own text: none is lost.
		"mixed": {`["the brief is wrong",{"cause":"missing-tool","kind":"environment","text":"no gh"},"the branch moved",{"kind":"task","text":"go vet fails"}]`, []problem.Found{
			{Kind: "task", Text: "the brief is wrong"}, {Kind: "environment", Cause: "missing-tool", Text: "no gh"},
			{Kind: "task", Text: "the branch moved"}, {Kind: "task", Text: "go vet fails"}}},
		"repeated": {`[{"kind":"task","text":"gh fails"},{"kind":"task","text":" gh  fails"},"gh fails"]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		// A Claude reviewer has the schema as text only: a wrong label must
		// not cost a whole review, nor hide the problem.
		"no kind":       {`[{"text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"unknown kind":  {`[{"kind":"tooling","cause":"other","text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"task, a cause": {`[{"kind":"task","cause":"other","text":"gh fails"}]`, []problem.Found{{Kind: "task", Text: "gh fails"}}},
		"no cause":      {`[{"kind":"environment","text":"gh fails"}]`, []problem.Found{{Kind: "environment", Cause: "other", Text: "gh fails"}}},
		"unknown cause": {`[{"kind":"environment","cause":"weather","text":"gh fails"}]`, []problem.Found{{Kind: "environment", Cause: "other", Text: "gh fails"}}},
	} {
		if got, err := parse(c.in); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, c.want)
		}
	}
	// A reply without the list has none: a reviewer that leaves out an empty
	// list has still reviewed.
	if f, err := ParseFindings([]byte(cleanFindings)); err != nil || f.Problems != nil {
		t.Errorf("no problems field: %+v, %v", f, err)
	}
	long := strings.Repeat("x", 2000)
	for _, in := range []string{`["` + long + `"]`, `[{"kind":"task","text":"` + long + `"}]`} {
		if got, err := parse(in); err != nil || len(got) != 1 || len([]rune(got[0].Text)) != problem.MaxLen {
			t.Errorf("a long problem: %+v, %v; want one of %d characters", got, err, problem.MaxLen)
		}
	}
	for name, bad := range map[string]string{
		"problems null":       `null`,
		"problems not a list": `"x"`,
		"problem a number":    `[7]`,
		"problem null":        `[null]`,
		"text not text":       `[{"kind":"task","text":7}]`,
		"problem a list":      `[["x"]]`,
	} {
		if _, err := parse(bad); err == nil {
			t.Errorf("%s: accepted %s", name, bad)
		}
	}
}

// A list key said twice in a reply has its lists joined, so an earlier problem
// is not lost to a later empty list; two verdicts are no verdict.
func TestFindingsRepeatedKeys(t *testing.T) {
	const finding = `{"severity":"P1","file":"%","line":1,"scenario":"s","fix":"f"}`
	a, b := strings.Replace(finding, "%", "a", 1), strings.Replace(finding, "%", "b", 1)
	f, err := ParseFindings([]byte(`{"verdict":"mergeable","findings":[` + a + `],"findings":[` + b + `],` +
		`"problems":[{"kind":"task","text":"x"}],"problems":["y",{"kind":"task","text":"x"}],"problems":[],"notes":["n"],"notes":["m"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Findings) != 2 || f.Findings[0].File != "a" || f.Findings[1].File != "b" {
		t.Errorf("findings %+v, want those of both lists in order", f.Findings)
	}
	if want := []problem.Found{{Kind: "task", Text: "x"}, {Kind: "task", Text: "y"}}; !slices.Equal(f.Problems, want) {
		t.Errorf("problems %+v, want %+v", f.Problems, want)
	}
	if want := []string{"n", "m"}; !slices.Equal(f.Notes, want) {
		t.Errorf("notes %q, want %q", f.Notes, want)
	}
	_, err = ParseFindings([]byte(`{"verdict":"not-mergeable","findings":[],"verdict":"mergeable"}`))
	if err == nil || !strings.Contains(err.Error(), "verdict is given twice") {
		t.Errorf("two verdicts: %v", err)
	}
	for _, bad := range []string{`"findings":[],"findings":null`, `"findings":"x","findings":[]`, `"findings":[],"problems":[],"problems":null`, `"findings":[],"notes":7,"notes":[]`} {
		if _, err := ParseFindings([]byte(`{"verdict":"mergeable",` + bad + `}`)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// findings.json is read back as it was written.
func TestFindingsProblemsRoundTrip(t *testing.T) {
	want := Findings{Verdict: "mergeable", Findings: []Finding{}, Problems: []problem.Found{
		{Kind: problem.Task, Text: "a"}, {Kind: problem.Environment, Cause: "missing-tool", Text: "b"}}}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ParseFindings(b); err != nil || !slices.Equal(got.Problems, want.Problems) {
		t.Errorf("%s read back as %+v, %v", b, got.Problems, err)
	}
}

// Each reviewer is told what its own launch leaves it without, so that it works
// around it from the start and does not report it: Codex its read-only sandbox
// and its unsaved session, Claude its three tools.
func TestReviewersAreToldTheirLimits(t *testing.T) {
	reviewHermetic(t)
	codexOnly := []string{"A shell command that runs inside the sandbox", "no network", "nobody is there to approve", "here-document", "with the option your tool has for that", "`fork_turns`", "`fork_context`"}
	claudeOnly := []string{"Read, Grep and Glob only", "no shell", "when they answer the same question", "name the check in `problems`"}
	check := func(who, prompt string, want, not []string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(prompt, w) {
				t.Errorf("%s prompt lacks %q:\n%s", who, w, prompt)
			}
		}
		for _, n := range not {
			if strings.Contains(prompt, n) {
				t.Errorf("%s prompt has %q, which is not its limit:\n%s", who, n, prompt)
			}
		}
	}

	dir := newJob(t, reviewDecision(t, 1, limits.CodexState{Available: true}), 1)
	stdin := filepath.Join(t.TempDir(), "stdin.txt")
	codex := fakeBin(t, "codex", `cat > '`+stdin+`'
while [ "$1" != "-o" ]; do shift; done; printf '%s' '`+cleanFindings+`' > "$2"
`)
	if err := (ReviewRunner{Codex: codex, Claude: "/nonexistent/claude"}).Run(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(stdin)
	if err != nil {
		t.Fatal(err)
	}
	check("Codex", string(got), codexOnly, claudeOnly)

	// A review that falls back to Claude gets Claude's limits, not Codex's.
	dir = newJob(t, reviewDecision(t, 1, limits.CodexState{Available: true}), 1)
	out := t.TempDir()
	broken := fakeBin(t, "codex", "cat > /dev/null\nexit 1\n")
	if err := (ReviewRunner{Codex: broken, Claude: fakeClaude(t, out, cleanFindings)}).Run(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if got, err = os.ReadFile(filepath.Join(out, "stdin.txt")); err != nil {
		t.Fatal(err)
	}
	check("Claude", string(got), claudeOnly, codexOnly)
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
	reply := `{"verdict":"mergeable","findings":[],"problems":[{"kind":"task","text":"change.diff is empty"},{"cause":"sandbox-refused","kind":"environment","text":"go test cannot write"}]}`
	if err := (ReviewRunner{Claude: fakeClaude(t, out, reply)}).Run(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	stdin, err := os.ReadFile(filepath.Join(out, "stdin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## What to put in `problems`", "`task`, what the coordinator must act on", "`environment`, what this prompt promises you", "always a `task` problem", "go in `notes`"} {
		if !strings.Contains(string(stdin), want) {
			t.Errorf("the prompt's words on problems lack %q:\n%s", want, stdin)
		}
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
	for i, want := range []problem.Found{{Kind: "task", Text: "change.diff is empty"}, {Kind: "environment", Cause: "sandbox-refused", Text: "go test cannot write"}} {
		r := problems[i]
		if r.Type != "review" || r.Name != id || r.Detail != want.Text || r.ProblemKind != want.Kind || r.Cause != want.Cause || r.UpProject != "p1" || r.Project != repo ||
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

// A problem record that cannot be written leaves the review done and its
// findings saved. The count and the last error go into the job's status, in
// the one write that makes it done, so they cannot be lost apart from it.
func TestProblemsNotLoggedAreInTheStatus(t *testing.T) {
	reviewHermetic(t)
	reply := `{"verdict":"mergeable","findings":[],"problems":[{"kind":"task","text":"a"},{"cause":"other","kind":"environment","text":"b"}]}`
	run := func() (dir, warning string) {
		dir = newJob(t, reviewDecision(t, 1, limits.CodexState{}), 1)
		if err := (ReviewRunner{Claude: fakeClaude(t, t.TempDir(), reply)}).Run(context.Background(), dir); err != nil {
			t.Fatal(err)
		}
		st, warning, err := ReviewOutcome(dir)
		if err != nil || st != StatusDone {
			t.Errorf("status %q, %v, want done", st, err)
		}
		return dir, warning
	}
	if _, w := run(); w != "" {
		t.Errorf("a log that can be written: warning %q", w)
	}
	// A folder in the log's place takes no record, from root either.
	path, err := declog.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(path), os.Mkdir(path, 0o700)); err != nil {
		t.Fatal(err)
	}
	dir, w := run()
	if !strings.HasPrefix(w, "2 problem records could not be written to the decision log, so qm watch and qm report do not have them; the last error: ") ||
		!strings.Contains(w, "is a directory") || strings.Contains(w, "\n") {
		t.Errorf("warning %q", w)
	}
	// On disk: done, then the warning on one line.
	raw, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(string(raw), "\n"); len(lines) != 3 || lines[0] != StatusDone || lines[2] != "" ||
		!strings.HasPrefix(lines[1], "2 problem records could not be written") || !strings.Contains(lines[1], "the last error: ") || !strings.Contains(lines[1], "is a directory") {
		t.Errorf("status file %q, want done and one line of warning", raw)
	}
	b, err := os.ReadFile(filepath.Join(dir, "findings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if f, err := ParseFindings(b); err != nil || len(f.Problems) != 2 {
		t.Errorf("findings.json: %+v, %v", f, err)
	}
}
