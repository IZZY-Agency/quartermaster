package watch

import (
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

// workerQ is an open question an attended worker named asker filed.
func workerQ(id, asker string) questions.Question {
	q := openQ(id, "Which tier", true)
	q.Asker = asker
	return q
}

// The answer to a running worker's question is its waiter's: the
// coordinator's watch does not end on it. Once the waiter told the worker,
// the watch prints the ruling once, for the coordinator to know, with
// nothing to do, and still does not end on it.
func TestRunningAskersAnswerIsNotTheCoordinators(t *testing.T) {
	a := answeredQ(workerQ("q1", "api-worker"), 2, "go", t0)
	f := &fake{snaps: []Snapshot{snap(row("api-worker", Working, t0))}, qs: [][]questions.Question{qs(a)}}
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Contains(out, "question q1") || !strings.Contains(out, "timeout") || len(f.notified) != 0 {
		t.Fatalf("notified %q, out:\n%s", f.notified, out)
	}
	f.told = questions.ToldMarks{questions.AnswerKey("q1"): {At: a.AnsweredAt.UnixNano(), By: questions.ByWaiter}}
	f.out.Reset()
	f.calls, f.qcall = 0, 0
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	want := "question q1 of api-worker answered: Which tier\n" +
		"  choice: 2. Drop it\n" +
		"  note: go\n" +
		"  blocked: the release\n" +
		"  told: api-worker, which acts on it; nothing for you to do\n"
	if !strings.Contains(out, want) || !strings.Contains(out, "timeout") || len(f.notified) != 0 {
		t.Fatalf("notified %q, out:\n%s", f.notified, out)
	}
	// Once only.
	f.out.Reset()
	f.calls, f.qcall = 0, 0
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "question q1") {
		t.Fatalf("ruling printed twice:\n%s", f.out.String())
	}
}

// A question whose asker no longer runs, and that no waiter told, is the
// coordinator's: its answer ends the watch as the coordinator's own does,
// and says who asked.
func TestGoneAskersAnswerIsTheCoordinators(t *testing.T) {
	a := answeredQ(workerQ("q1", "api-worker"), 1, "", t0)
	f := &fake{snaps: []Snapshot{snap(row("api-worker", Stopped, t0), row("other", Working, t0))}, qs: [][]questions.Question{qs(a)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "question q1 of api-worker answered: Which tier\n") ||
		!strings.Contains(out, "  asker: api-worker no longer waits for it; the question is yours\n") || len(f.notified) == 0 {
		t.Fatalf("notified %q, out:\n%s", f.notified, out)
	}
}

// A set-aside of a running worker's question is discussed in its own
// conversation: not the coordinator's event. Once its asker is gone and no
// waiter told it, it is.
func TestWorkerSetAsideGoesToItsAsker(t *testing.T) {
	q := workerQ("q1", "api-worker")
	q.Discussion = &questions.Discussion{Since: t0, Via: "page"}
	f := &fake{snaps: []Snapshot{snap(row("api-worker", Working, t0))}, qs: [][]questions.Question{qs(q)}}
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "set aside") {
		t.Fatalf("out:\n%s", f.out.String())
	}
	f.snaps = []Snapshot{snap(row("api-worker", Stopped, t0), row("other", Working, t0))}
	f.out.Reset()
	f.calls, f.qcall = 0, 0
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "question q1 set aside to discuss") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}

// An idle asker with no waiter (a worker resumed after a restart, one that
// never started qm questions wait) leaves its answer to no one: the
// coordinator takes it, and claims it told, so a waiter started later does
// not tell it again. A waiter that runs keeps it the asker's.
func TestIdleAskerWithoutWaiterIsTakenOver(t *testing.T) {
	a := answeredQ(workerQ("q1", "api-worker"), 1, "", t0)
	f := &fake{snaps: []Snapshot{snap(row("api-worker", Waiting, t0))}, qs: [][]questions.Question{qs(a)},
		waiters: map[string]bool{"api-worker": true}}
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "question q1") {
		t.Fatalf("a waited question was taken over:\n%s", f.out.String())
	}
	f.waiters = nil
	f.out.Reset()
	f.calls, f.qcall = 0, 0
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "  asker: api-worker no longer waits for it; the question is yours\n") {
		t.Fatalf("out:\n%s", f.out.String())
	}
	if f.told[questions.AnswerKey("q1")] != (questions.ToldMark{At: a.AnsweredAt.UnixNano(), By: questions.ByWatch}) {
		t.Errorf("takeover not claimed told: %v", f.told)
	}
}

// A takeover the waiter claimed first is the waiter's: the watch prints the
// ruling instead and does not end on it.
func TestTakeoverLosesToTheWaiter(t *testing.T) {
	a := answeredQ(workerQ("q1", "api-worker"), 1, "", t0)
	f := &fake{snaps: []Snapshot{snap(row("other", Working, t0))}, qs: [][]questions.Question{qs(a)}}
	claims := 0
	f.told = questions.ToldMarks{}
	f.claimHook = func() {
		claims++
		f.told[questions.AnswerKey("q1")] = questions.ToldMark{At: a.AnsweredAt.UnixNano(), By: questions.ByWaiter}
	}
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if strings.Contains(out, "the question is yours") || !strings.Contains(out, "told: api-worker") || claims == 0 {
		t.Fatalf("claims %d, out:\n%s", claims, out)
	}
}

// A takeover the watch claimed but did not report (cut off between the told
// claim and its own mark) is reported as the coordinator's by the next
// watch, never as a ruling the worker acts on.
func TestTakeoverCutShortIsReportedAgain(t *testing.T) {
	a := answeredQ(workerQ("q1", "api-worker"), 1, "", t0)
	f := &fake{snaps: []Snapshot{snap(row("other", Working, t0))}, qs: [][]questions.Question{qs(a)},
		told: questions.ToldMarks{questions.AnswerKey("q1"): {At: a.AnsweredAt.UnixNano(), By: questions.ByWatch}}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "the question is yours") || strings.Contains(out, "nothing for you to do") {
		t.Fatalf("out:\n%s", out)
	}
}

// A set-aside told to its asker stays in its conversation while the asker
// lives (even stopped, talking with the owner); once the asker is gone it is
// the coordinator's, reported once.
func TestToldSetAsideOfAGoneAskerIsTakenOver(t *testing.T) {
	q := workerQ("q1", "api-worker")
	q.Discussion = &questions.Discussion{Since: t0, Via: "page"}
	told := questions.ToldMarks{questions.DiscussionKey("q1"): {At: t0.UnixNano(), By: questions.ByWaiter}}
	f := &fake{snaps: []Snapshot{snap(row("api-worker", Stopped, t0), row("other", Working, t0))}, qs: [][]questions.Question{qs(q)}, told: told}
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "set aside to discuss") {
		t.Fatalf("a living asker's set-aside taken over:\n%s", f.out.String())
	}
	f.snaps = []Snapshot{snap(row("api-worker", Gone, t0), row("other", Working, t0))}
	f.out.Reset()
	f.calls, f.qcall = 0, 0
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "question q1 set aside to discuss") || !strings.Contains(out, "the question is yours") {
		t.Fatalf("out:\n%s", out)
	}
}

// A ruling the coordinator settled on a set-aside it took over is no
// worker's ruling: not printed as one.
func TestSettledTakeoverIsNoRuling(t *testing.T) {
	q := workerQ("q1", "api-worker")
	q.Discussion = &questions.Discussion{Since: t0, Via: "page"}
	f := &fake{snaps: []Snapshot{snap(row("other", Working, t0))}, qs: [][]questions.Question{qs(q)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "set aside to discuss") {
		t.Fatalf("not taken over:\n%s", f.out.String())
	}
	s := answeredQ(q, 1, "the owner said so", t0.Add(time.Minute))
	s.Answer.Via = questions.ViaConversation
	f.qs = [][]questions.Question{qs(s)}
	f.out.Reset()
	f.calls, f.qcall = 0, 0
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "nothing for you to do") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}

// The asker is matched by its full name only: another worker whose bare
// name equals it does not hold its question.
func TestAskerMatchedByFullName(t *testing.T) {
	a := answeredQ(workerQ("q1", "api"), 1, "", t0)
	r := row("proj-api", Working, t0)
	r.Base = "api"
	f := &fake{snaps: []Snapshot{snap(r)}, qs: [][]questions.Question{qs(a)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "the question is yours") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}

// A silent asker is in a turn (a long tool call): its question stays its own.
func TestSilentAskerKeepsItsQuestion(t *testing.T) {
	a := answeredQ(workerQ("q1", "api-worker"), 1, "", t0)
	f := &fake{snaps: []Snapshot{snap(row("api-worker", Silent, t0))}, qs: [][]questions.Question{qs(a)}}
	if err := run(t, f, timeout(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "question q1") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}

// A waiter whose worker is gone holds nothing: the question is taken over.
func TestWaiterOfAGoneAskerHoldsNothing(t *testing.T) {
	a := answeredQ(workerQ("q1", "api-worker"), 1, "", t0)
	f := &fake{snaps: []Snapshot{snap(row("api-worker", Gone, t0), row("other", Working, t0))}, qs: [][]questions.Question{qs(a)},
		waiters: map[string]bool{"api-worker": true}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "the question is yours") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}
