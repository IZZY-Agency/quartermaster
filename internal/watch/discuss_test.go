package watch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

func asideQ(q questions.Question, note string, at time.Time) questions.Question {
	q.Discussion = &questions.Discussion{Since: at, Note: note, Via: "page"}
	return q
}

func TestDiscussionIsAnEventReportedOnce(t *testing.T) {
	q := openQ("0abc123", "Which colour for the row", true)
	q.Issue = "#172"
	d := asideQ(q, "which costs less?", t0.Add(time.Minute))
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0))}, qs: [][]questions.Question{qs(q), qs(d)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	want := "question 0abc123 set aside to discuss: Which colour for the row\n" +
		"  note: which costs less?\n" +
		"  blocks: the release\n" +
		"  issue: #172\n" +
		"  to do: bring this question to the conversation now, in full, and record the owner's ruling with qm questions settle 0abc123 --note TEXT [--choice N]\n"
	if !strings.Contains(out, want) {
		t.Fatalf("out:\n%s", out)
	}
	if len(f.notified) != 1 || f.notified[0] != "question 0abc123 set aside to discuss" {
		t.Fatalf("notified %q", f.notified)
	}
	if f.answers.marks[discussionKey("0abc123")].Answered != d.Discussion.Since.UnixNano() {
		t.Fatalf("marks %v", f.answers.marks)
	}
	// A restarted watch does not report it again; it still waits for its answer.
	again(f, snap(row("w", Working, t0)), snap(row("w", Stopped, t0.Add(time.Minute))))
	f.qcall = 0
	f.qs = [][]questions.Question{qs(d)}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Contains(out, "set aside") || !strings.Contains(out, "w stopped") {
		t.Fatalf("reported twice:\n%s", out)
	}
}

func TestSettledAnswerIsNotReported(t *testing.T) {
	q := asideQ(openQ("q1", "One", false), "", t0.Add(-time.Minute))
	s := answeredQ(q, 1, "the owner said keep it", t0)
	s.Answer.Via = questions.ViaConversation
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(s)}}
	f.answers.marks = Marks{discussionKey("q1"): {Answered: q.Discussion.Since.UnixNano()}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Contains(out, "answered") || len(f.notified) != 0 {
		t.Fatalf("a settled answer was reported:\n%s", out)
	}
}

func TestOwnAnswerIsSaidInWords(t *testing.T) {
	a := answeredQ(openQ("q1", "One", false), 0, "neither: do z", t0)
	got := AnswerText(a)
	if !strings.Contains(got, "  choice: none of the options; the owner wrote their own answer\n  note: neither: do z\n") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestQuestionsInDiscussionAreCountedApart(t *testing.T) {
	waiting := openQ("q1", "One", false)
	blocking := openQ("q2", "Two", true)
	aside := asideQ(openQ("q3", "Three", true), "", t0)
	if got := QuestionsLine(qs(waiting, blocking, aside)); got != "qm watch: 2 open questions, 1 blocking: q2 (Two); 1 in discussion: q3 (Three)\n" {
		t.Errorf("QuestionsLine = %q", got)
	}
	if got := QuestionsLine(qs(aside)); got != "qm watch: no question waits for the owner; 1 in discussion: q3 (Three)\n" {
		t.Errorf("QuestionsLine alone = %q", got)
	}
	if got := waitingForAnswers(qs(waiting, aside)); got != "the answers to 1 open question and 1 question in discussion" {
		t.Errorf("waitingForAnswers = %q", got)
	}
	if got := waitingForAnswers(qs(aside)); got != "the answer to 1 question in discussion" {
		t.Errorf("waitingForAnswers alone = %q", got)
	}
	if got := waitingForAnswers(qs(blocking, waiting)); got != "the answers to 2 open questions (1 blocking)" {
		t.Errorf("waitingForAnswers unchanged = %q", got)
	}
}

func TestDiscussionKeepsTheWatchWaiting(t *testing.T) {
	aside := asideQ(openQ("q1", "One", true), "", t0.Add(-time.Hour))
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(aside), qs(aside), qs(answeredQ(aside, 1, "", t0))}}
	f.answers.marks = Marks{discussionKey("q1"): {Answered: aside.Discussion.Since.UnixNano()}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "waiting for the answer to 1 question in discussion\n") || !strings.Contains(out, "question q1 answered") {
		t.Fatalf("out:\n%s", out)
	}
}

// A watch whose reading still shows the question in discussion does not
// report it once another watch reported its answer.
func TestDiscussionAfterItsAnswerIsNotReported(t *testing.T) {
	d := asideQ(openQ("q1", "One", false), "", t0)
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(d)}}
	f.answers.marks = Marks{questionKey("q1"): {Answered: t0.Add(time.Minute).UnixNano()}}
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Contains(out, "set aside") {
		t.Fatalf("reported after its answer:\n%s", out)
	}
}

// The discussion's mark survives a 0.6.3 watch rewriting the file: it is
// kept in the field that version knows, under a key of its own.
func TestDiscussionMarkUsesAFieldOldWatchesKeep(t *testing.T) {
	m := Marks{discussionKey("q1"): {Answered: 42}}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var old map[string]struct {
		Answered int64 `json:"answered,omitempty"`
	}
	if err := json.Unmarshal(b, &old); err != nil || old["discussion:q1"].Answered != 42 {
		t.Fatalf("%s: %v", b, err)
	}
}
