package spawn

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/limits"
)

// A reviewer's failure can quote its reply, and so the prompt: neither the
// record of a failed review nor the one of a review that fell back to Claude
// carries it. The record says where it is: the job's folder.
func TestReviewRecordsCarryNoErrorText(t *testing.T) {
	const quoted = "quoted-reply-text"
	const reply = `{"verdict":"` + quoted + `","findings":[]}`
	// A Codex whose last message is not usable: the parse error quotes it.
	codex := "cat > /dev/null\nwhile [ $# -gt 0 ]; do [ \"$1\" = -o ] && last=\"$2\"; shift; done\nprintf '%s' '" + reply + "' > \"$last\"\n"
	for name, c := range map[string]struct {
		codex  string
		claude string // the result of Claude's run
		kind   string
	}{
		"Claude's review fails":            {claude: reply, kind: "error"},
		"Codex's reply sends it to Claude": {codex: codex, claude: cleanFindings, kind: "review"},
		"both fail":                        {codex: codex, claude: reply, kind: "error"},
	} {
		t.Run(name, func(t *testing.T) {
			reviewHermetic(t)
			r := ReviewRunner{Claude: fakeClaude(t, t.TempDir(), c.claude)}
			if c.codex != "" {
				r.Codex = fakeBin(t, "codex", c.codex)
			}
			dir := newJob(t, reviewDecision(t, 1, limits.CodexState{Available: c.codex != ""}), 1)
			err := r.Run(context.Background(), dir)
			if (err != nil) != (c.kind == "error") {
				t.Fatalf("Run: %v", err)
			}
			recs := loggedReviews(t)
			if len(recs) != 1 || recs[0].Kind != c.kind {
				t.Fatalf("records %+v, want one %s record", recs, c.kind)
			}
			b, err := json.Marshal(recs[0])
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), quoted) {
				t.Errorf("the record carries the reply's text: %s", b)
			}
			where := "reviews/" + filepath.Base(dir) + "/log"
			if !strings.Contains(string(b), where) {
				t.Errorf("the record does not say where the error is (%s): %s", where, b)
			}
			log, err := os.ReadFile(filepath.Join(dir, logFile))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(log), `findings: verdict "`+quoted+`"`) {
				t.Errorf("the job's log lacks the error:\n%s", log)
			}
		})
	}
}

// A job that fails before its reviewer runs says why in its log too.
func TestEarlyFailureIsInTheLog(t *testing.T) {
	reviewHermetic(t)
	dir := newJob(t, reviewDecision(t, 1, limits.CodexState{}), 1)
	if err := os.Remove(filepath.Join(dir, promptFile)); err != nil {
		t.Fatal(err)
	}
	if err := (ReviewRunner{}).Run(context.Background(), dir); err == nil {
		t.Fatal("no error")
	}
	log, err := os.ReadFile(filepath.Join(dir, logFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "qm: review failed: ") || !strings.Contains(string(log), promptFile) {
		t.Errorf("log:\n%s", log)
	}
}
