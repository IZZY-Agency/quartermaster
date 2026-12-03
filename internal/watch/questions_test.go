package watch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

// questions reads f.qs in order, the last one repeating; nil without any.
func (f *fake) questions() func(context.Context) ([]questions.Question, error) {
	if f.qs == nil && f.qerr == nil {
		return nil
	}
	return func(context.Context) ([]questions.Question, error) {
		if f.qerr != nil {
			return nil, f.qerr
		}
		qs := f.qs[min(f.qcall, len(f.qs)-1)]
		f.qcall++
		return qs, nil
	}
}

func openQ(id, title string, blocking bool) questions.Question {
	return questions.Question{V: 1, ID: id, Project: "p", Created: t0.Add(-time.Hour), Title: title,
		Options: []questions.Option{{Text: "Keep it"}, {Text: "Drop it"}}, Pick: 1,
		Blocks: "the release", Blocking: blocking, State: questions.StateOpen}
}

func answeredQ(q questions.Question, choice int, note string, at time.Time) questions.Question {
	q.State, q.AnsweredAt = questions.StateAnswered, at
	q.Answer = &questions.Answer{Choice: choice, Note: note, Via: "terminal"}
	return q
}

func withdrawnQ(q questions.Question, at time.Time) questions.Question {
	q.State, q.WithdrawnAt, q.WithdrawnReason = questions.StateWithdrawn, at, "no longer matters"
	return q
}

func qs(q ...questions.Question) []questions.Question { return q }

func TestAnswerEndsTheWatchWithItsText(t *testing.T) {
	q := openQ("0abc123", "Which colour for the row", true)
	q.Issue = "#139"
	a := answeredQ(q, 2, "and say why", t0.Add(time.Minute))
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0))}, qs: [][]questions.Question{qs(q), qs(q), qs(a)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	want := "question 0abc123 answered: Which colour for the row\n" +
		"  choice: 2. Drop it\n" +
		"  note: and say why\n" +
		"  blocked: the release\n" +
		"  issue: #139\n"
	if !strings.Contains(out, want) || f.qcall != 3 {
		t.Fatalf("looks %d, out:\n%s", f.qcall, out)
	}
	// The notifier gets the id alone: the question's text stays on this machine.
	if len(f.notified) != 1 || f.notified[0] != "question 0abc123 answered" {
		t.Fatalf("notified %q", f.notified)
	}
	// The answer's mark is kept apart from the workers' marks.
	if f.answers.marks[questionKey("0abc123")].Answered != a.AnsweredAt.UnixNano() || f.store.updates != 0 {
		t.Fatalf("answers %v, worker marks %v", f.answers.marks, f.store.marks)
	}
}

func TestAnswerIsReportedOnceAcrossRestarts(t *testing.T) {
	// Answered while no watch ran: the next watch reports it.
	a := answeredQ(openQ("q1", "T", false), 1, "", t0.Add(-time.Minute))
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(a)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "question q1 answered: T\n  choice: 1. Keep it\n") {
		t.Fatalf("not reported:\n%s", f.out.String())
	}
	// A restarted watch does not report it again, nor list it.
	again(f, snap(row("w", Working, t0)), snap(row("w", Stopped, t0.Add(time.Minute))))
	f.qcall = 0
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Contains(out, "q1") || !strings.Contains(out, "w stopped") {
		t.Fatalf("reported twice or listed:\n%s", out)
	}
}

func TestAnswerOnlyNoteHasNoChoice(t *testing.T) {
	q := openQ("q1", "T", false)
	q.Options, q.Pick = []questions.Option{}, 0
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(answeredQ(q, 0, "ship it", t0))}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "  choice: none, a note only\n  note: ship it\n") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestSeveralAnswersInOneLookArePrintedTogether(t *testing.T) {
	q1, q2 := openQ("q1", "One", false), openQ("q2", "Two", true)
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(q1, q2), qs(answeredQ(q1, 1, "", t0), answeredQ(q2, 2, "", t0))}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "question q1 answered: One") || !strings.Contains(out, "question q2 answered: Two") || len(f.notified) != 2 {
		t.Fatalf("notified %q, out:\n%s", f.notified, out)
	}
}

func TestAnswerAndWorkerEventInOneLook(t *testing.T) {
	q := openQ("q1", "One", false)
	f := &fake{snaps: []Snapshot{snap(row("w", Stopped, t0))}, qs: [][]questions.Question{qs(answeredQ(q, 1, "", t0))}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "w stopped") || !strings.Contains(out, "question q1 answered") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestAnswerClaimedByAnotherWatchIsTheirs(t *testing.T) {
	a := answeredQ(openQ("q1", "One", false), 1, "", t0)
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0))}, qs: [][]questions.Question{qs(a)}}
	f.answers.onUpdate = func(m Marks) { m[questionKey("q1")] = Mark{Answered: a.AnsweredAt.UnixNano()} }
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Contains(out, "answered") || !strings.Contains(out, "timeout") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestWithdrawalIsNoEvent(t *testing.T) {
	q := openQ("q1", "One", false)
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(q), qs(withdrawnQ(q, t0))}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if strings.Contains(out, "answered") || len(f.notified) != 0 || f.qcall != 2 {
		t.Fatalf("looks %d, notified %q, out:\n%s", f.qcall, f.notified, out)
	}
	if !strings.HasSuffix(out, "qm watch: no worker or open question left to wait for\n") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestOpenQuestionsAloneKeepTheWatchAlive(t *testing.T) {
	q := openQ("q1", "One", true)
	looks := [][]questions.Question{qs(q), qs(q), qs(q), qs(q), qs(answeredQ(q, 1, "", t0))}
	o := opts()
	o.Checkin = 15 * time.Second // no check-in with only questions open
	f := &fake{snaps: []Snapshot{snap()}, qs: looks}
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if f.qcall != 5 || !strings.Contains(out, "question q1 answered") || strings.Contains(out, "check-in") {
		t.Fatalf("looks %d, out:\n%s", f.qcall, out)
	}
	if strings.Count(out, "qm watch: no worker to wait for; waiting for the answer to 1 open question (1 blocking)\n") != 1 {
		t.Fatalf("not said once what it waits for:\n%s", out)
	}
}

func TestQuestionsOutliveTheWorkers(t *testing.T) {
	// The worker is marked done (it leaves the snapshot); the question stays open.
	q := openQ("q1", "One", false)
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0)), snap(row("w", Working, t0)), snap()}, qs: [][]questions.Question{qs(q)}}
	if err := run(t, f, timeout(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if strings.Count(out, "qm watch: no worker left to wait for; waiting for the answer to 1 open question\n") != 1 || !strings.Contains(out, "timeout") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestNeitherWorkersNorQuestions(t *testing.T) {
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{nil}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.HasSuffix(out, "qm watch: no worker to wait for\n") || f.calls != 1 {
		t.Fatalf("out:\n%s", out)
	}
}

func TestCheckinCountsOpenQuestions(t *testing.T) {
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0))}, qs: [][]questions.Question{qs(openQ("q1", "One", false), openQ("q2", "Two", true), openQ("q3", "Three", true))}}
	if err := run(t, f, checkinOpts(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := afterTable(f.out.String())
	if !strings.Contains(out, "qm watch: 3 open questions, 2 blocking: q2 (Two), q3 (Three)\n") {
		t.Fatalf("out:\n%s", out)
	}
	// Without open questions the check-in has no such line.
	f2 := &fake{snaps: []Snapshot{snap(row("w", Working, t0))}, qs: [][]questions.Question{nil}}
	if err := run(t, f2, checkinOpts(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f2.out.String(), "open question") {
		t.Fatalf("out:\n%s", f2.out.String())
	}
}

func TestOpenQuestionsWithWorkersAreSaidAtTheStart(t *testing.T) {
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0))}, qs: [][]questions.Question{qs(openQ("q1", "One", false))}}
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Count(out, "qm watch: 1 open question, none blocking\n") != 1 {
		t.Fatalf("out:\n%s", out)
	}
}

func TestNamedWatchIgnoresQuestions(t *testing.T) {
	a := answeredQ(openQ("q1", "One", false), 1, "", t0)
	o := timeout(time.Minute)
	o.Names = []string{"w"}
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0))}, qs: [][]questions.Question{qs(a, openQ("q2", "Two", true))}}
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Contains(out, "question") || f.qcall != 0 || len(f.answers.marks) != 0 {
		t.Fatalf("looks %d, out:\n%s", f.qcall, out)
	}
	// With the named worker stopped and a question open, it ends as before.
	f = &fake{snaps: []Snapshot{snap(row("w", Stopped, t0))}, qs: [][]questions.Question{qs(openQ("q2", "Two", true))}}
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "w stopped") || strings.Contains(out, "question") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestAnswerTextIsPlain(t *testing.T) {
	q := openQ("q1", "Ti\x1b[2Jtle\u202e", false)
	q.Options[0].Text = "Keep\x07 it\nnow"
	q.Blocks = "the\rrelease"
	a := answeredQ(q, 1, "line one\x1b]0;x\x07\nline two", t0)
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(a)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	want := "question q1 answered: Ti[2Jtle\n  choice: 1. Keep it now\n  note: line one]0;x\n    line two\n  blocked: the release\n"
	if !strings.Contains(out, want) {
		t.Fatalf("out:\n%q", out)
	}
	if strings.ContainsAny(out, "\x1b\x07\r\u202e") || strings.ContainsAny(strings.Join(f.notified, ""), "\x1b\x07\r\n\u202e") {
		t.Fatalf("a control character left: %q %q", out, f.notified)
	}
}

func TestQuestionsNotReadKeepTheWatchGoing(t *testing.T) {
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0)), snap(row("w", Working, t0)), snap(row("w", Stopped, t0))}, qerr: errors.New("folder\x1b gone")}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "w stopped") || strings.Count(f.err.String(), "qm watch: questions not read: folder gone\n") != 1 {
		t.Fatalf("out:\n%s\nerr:\n%s", f.out.String(), f.err.String())
	}
}

func TestQuestionsFailureKeepsTheLastReading(t *testing.T) {
	// The folder fails after one reading: the open question is still waited
	// for, so the watch does not end with nothing to wait for.
	q := openQ("q1", "One", false)
	f := &fake{snaps: []Snapshot{snap()}, qs: [][]questions.Question{qs(q)}}
	read := f.questions()
	looks := 0
	d := f.deps()
	d.Questions = func(ctx context.Context) ([]questions.Question, error) {
		looks++
		if looks > 1 {
			return nil, errors.New("gone")
		}
		return read(ctx)
	}
	f.now = t0
	if err := Run(context.Background(), timeout(time.Minute), d); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "timeout") || looks < 3 {
		t.Fatalf("looks %d, out:\n%s", looks, out)
	}
}

func TestSlowFirstReadingIsWaitedFor(t *testing.T) {
	// No worker, and the folder's first reading is still running: the watch
	// does not end as if there were no question.
	a := answeredQ(openQ("q1", "One", false), 1, "", t0)
	f := &fake{snaps: []Snapshot{snap()}}
	looks := 0
	d := f.deps()
	d.Questions = func(context.Context) ([]questions.Question, error) {
		looks++
		if looks < 3 {
			return nil, ErrQuestionsPending
		}
		return qs(a), nil
	}
	f.now = t0
	if err := Run(context.Background(), opts(), d); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if looks != 3 || !strings.Contains(out, "question q1 answered") || strings.Count(out, "qm watch: waiting for the question folder to be read\n") != 1 {
		t.Fatalf("looks %d, out:\n%s", looks, out)
	}
}

func TestPendingFolderEndsAtTheTimeout(t *testing.T) {
	f := &fake{snaps: []Snapshot{snap()}}
	d := f.deps()
	d.Questions = func(context.Context) ([]questions.Question, error) { return nil, ErrQuestionsPending }
	f.now = t0
	if err := Run(context.Background(), timeout(time.Minute), d); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "timeout") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestFolderThatFailsFirstEndsAsBefore(t *testing.T) {
	// A folder that cannot be read at all is no question to wait for.
	f := &fake{snaps: []Snapshot{snap()}, qerr: errors.New("not a folder")}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.HasSuffix(out, "qm watch: no worker to wait for\n") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestPartialReadingKeepsTheQuestionsItMissed(t *testing.T) {
	// q1's file cannot be read for a while: it is still open as far as the
	// watch knows, so the watch goes on waiting for it.
	q1, q2 := openQ("q1", "One", false), withdrawnQ(openQ("q2", "Two", false), t0)
	f := &fake{snaps: []Snapshot{snap()}}
	looks := 0
	d := f.deps()
	d.Questions = func(context.Context) ([]questions.Question, error) {
		looks++
		switch looks {
		case 1:
			return qs(q1, q2), nil
		case 2, 3:
			return qs(q2), errors.New("q1.json: bad")
		}
		return qs(answeredQ(q1, 2, "", t0), q2), nil
	}
	f.now = t0
	if err := Run(context.Background(), opts(), d); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); looks != 4 || !strings.Contains(out, "question q1 answered") {
		t.Fatalf("looks %d, out:\n%s", looks, out)
	}
}
