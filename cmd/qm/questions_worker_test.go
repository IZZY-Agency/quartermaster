package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

// attendedWorker makes this process an attended worker named name.
func attendedWorker(t *testing.T, name string) {
	t.Helper()
	t.Setenv("QM_ROLE", "worker")
	t.Setenv("QM_SESSION_NAME", name)
	t.Setenv("QM_ATTENDED", "1")
}

// fastWait makes qm questions wait look every 20ms.
func fastWait(t *testing.T) {
	t.Helper()
	old := waitLook
	waitLook = 20 * time.Millisecond
	t.Cleanup(func() { waitLook = old })
}

// A quiet worker's qm ask is refused, with whom to ask; nothing is filed.
func TestAskInQuietWorkerRefused(t *testing.T) {
	proj := questionProject(t)
	t.Setenv("QM_ROLE", "worker")
	t.Setenv("QM_SESSION_NAME", "api-worker")
	t.Setenv("QM_ATTENDED", "")
	code, _, errOut := runQM("ask", askFile(t, retryQuestion))
	if code == 0 || !strings.Contains(errOut, "ask the coordinator") {
		t.Fatalf("exit %d: %q", code, errOut)
	}
	if qs, _ := questions.List(proj); len(qs) != 0 {
		t.Errorf("filed %v", qs)
	}
}

// An attended worker's question records its name, and qm ask says to wait
// for it in the background.
func TestAskInAttendedWorkerRecordsAsker(t *testing.T) {
	proj := questionProject(t)
	attendedWorker(t, "api-worker")
	code, out, errOut := runQM("ask", askFile(t, retryQuestion))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	qs, _ := questions.List(proj)
	if len(qs) != 1 || qs[0].Asker != "api-worker" {
		t.Fatalf("stored %+v", qs)
	}
	if !strings.Contains(out, "filed question "+qs[0].ID+":") || !strings.Contains(out, "qm questions wait") {
		t.Errorf("output %q", out)
	}
	// The list and the full view say who asked.
	if _, out, _ := runQM("questions"); !strings.Contains(out, "(asked by api-worker)") {
		t.Errorf("list %q", out)
	}
	if _, out, _ := runQM("questions", qs[0].ID); !strings.Contains(out, "asked by: api-worker\n") {
		t.Errorf("show %q", out)
	}
}

// The coordinator's question says no asker anywhere.
func TestCoordinatorsQuestionShowsNoAsker(t *testing.T) {
	proj := questionProject(t)
	file(t, proj, questions.Draft{Title: "Mine"}, time.Now())
	if _, out, _ := runQM("questions"); strings.Contains(out, "asked by") {
		t.Errorf("list %q", out)
	}
}

// qm questions wait ends with the worker's answer, told once; the next run
// has nothing to wait for.
func TestWaitTellsTheAnswerOnce(t *testing.T) {
	proj := questionProject(t)
	attendedWorker(t, "api-worker")
	fastWait(t)
	q, err := questions.FileBy(proj, "api-worker", questions.Draft{Title: "Which tier?", Options: []questions.Option{{Text: "basic"}, {Text: "pro"}}, Blocks: "the export"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Another asker's answer is not this worker's.
	other, _ := questions.FileBy(proj, "other", questions.Draft{Title: "Other?"}, time.Now())
	if _, err := questions.AnswerQuestion(proj, other.ID, 0, "x", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = questions.AnswerQuestion(proj, q.ID, 2, "and log it", "page", time.Now())
	}()
	code, out, errOut := runQM("questions", "wait")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	want := "question " + q.ID + " of api-worker answered: Which tier?\n  choice: 2. pro\n  note: and log it\n  blocked: the export\n"
	if !strings.Contains(out, want) || strings.Contains(out, other.ID) {
		t.Fatalf("out:\n%s", out)
	}
	told, _ := questions.Told(proj)
	a, _ := questions.Load(proj, q.ID)
	if told[questions.AnswerKey(q.ID)] != (questions.ToldMark{At: a.AnsweredAt.UnixNano(), By: questions.ByWaiter}) {
		t.Errorf("told %v", told)
	}
	code, out, _ = runQM("questions", "wait")
	if code != 0 || !strings.Contains(out, "no open question of yours") {
		t.Fatalf("exit %d, second run:\n%s", code, out)
	}
}

// A set-aside ends the wait, saying to bring it to this conversation and
// settle it from there; a ruling settled here is not told back.
func TestWaitTellsTheSetAside(t *testing.T) {
	proj := questionProject(t)
	attendedWorker(t, "api-worker")
	fastWait(t)
	q, _ := questions.FileBy(proj, "api-worker", questions.Draft{Title: "Which tier?"}, time.Now())
	if _, err := questions.Discuss(context.Background(), proj, q.ID, "call me", "page", time.Now()); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runQM("questions", "wait")
	if code != 0 || !strings.Contains(out, "question "+q.ID+" set aside to discuss: Which tier?") ||
		!strings.Contains(out, "qm questions settle "+q.ID) {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	if _, err := questions.Settle(context.Background(), proj, q.ID, 0, "basic, said the owner", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runQM("questions", "wait"); !strings.Contains(out, "no open question of yours") {
		t.Fatalf("settled ruling told back:\n%s", out)
	}
}

// Only an attended worker waits for its questions.
func TestWaitOutsideAttendedWorker(t *testing.T) {
	questionProject(t)
	t.Setenv("QM_ROLE", "")
	if code, _, errOut := runQM("questions", "wait"); code == 0 || !strings.Contains(errOut, "attended worker") {
		t.Fatalf("exit %d: %q", code, errOut)
	}
}

// A wait whose worker session ended (an orphan left by a crash) tells no
// one: it ends without claiming, so the coordinator's watch takes the
// answer over.
func TestWaitOrphanEndsWithoutClaiming(t *testing.T) {
	proj := questionProject(t)
	attendedWorker(t, "api-worker")
	fastWait(t)
	old := sessionGone
	sessionGone = func(int) bool { return true }
	t.Cleanup(func() { sessionGone = old })
	oldFind := findSession
	findSession = func() int { return 4242 }
	t.Cleanup(func() { findSession = oldFind })
	q, _ := questions.FileBy(proj, "api-worker", questions.Draft{Title: "Which tier?"}, time.Now())
	if _, err := questions.AnswerQuestion(proj, q.ID, 0, "basic", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runQM("questions", "wait")
	if code != 0 || !strings.Contains(out, "session ended") || strings.Contains(out, "answered") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if told, _ := questions.Told(proj); len(told) != 0 {
		t.Errorf("an orphan claimed %v", told)
	}
}

// With no Claude Code session found, the wait says so on stderr: an orphaned
// wait could not notice its session end.
func TestWaitWithoutSessionSaysSo(t *testing.T) {
	proj := questionProject(t)
	attendedWorker(t, "api-worker")
	fastWait(t)
	oldFind := findSession
	findSession = func() int { return 0 }
	t.Cleanup(func() { findSession = oldFind })
	q, _ := questions.FileBy(proj, "api-worker", questions.Draft{Title: "Which tier?"}, time.Now())
	if _, err := questions.AnswerQuestion(proj, q.ID, 0, "basic", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, _, errOut := runQM("questions", "wait")
	if !strings.Contains(errOut, "no Claude Code session found") {
		t.Errorf("stderr: %q", errOut)
	}
}

// A wait that finds the told marks damaged says so on stderr, once: what was
// kept, and that an answer given before and not yet told will not be told.
func TestWaitSaysTheToldMarksStartedAgain(t *testing.T) {
	proj := questionProject(t)
	attendedWorker(t, "api-worker")
	fastWait(t)
	oldFind := findSession
	findSession = func() int { return 0 }
	t.Cleanup(func() { findSession = oldFind })
	q, _ := questions.FileBy(proj, "api-worker", questions.Draft{Title: "Which tier?"}, time.Now())
	dir, _ := questions.Dir(proj)
	if err := os.WriteFile(filepath.Join(dir, ".told.json"), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, err := questions.AnswerQuestion(proj, q.ID, 0, "basic", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, _, errOut := runQM("questions", "wait")
	if n := strings.Count(errOut, "started again"); n != 1 || !strings.Contains(errOut, ".told.json.bad-") || !strings.Contains(errOut, "qm questions --all") {
		t.Errorf("stderr (%d notes): %q", n, errOut)
	}
}

// Answering and setting aside are the owner's: refused in any session qm
// started. Settling and withdrawing are the asker's: an attended worker
// settles or withdraws its own questions only; a quiet worker none.
func TestQuestionActionsByRole(t *testing.T) {
	proj := questionProject(t)
	mine, _ := questions.FileBy(proj, "api-worker", questions.Draft{Title: "Mine?"}, time.Now())
	coords := file(t, proj, questions.Draft{Title: "Coordinator's?"}, time.Now())
	attendedWorker(t, "api-worker")
	for _, args := range [][]string{
		{"answer", mine.ID, "--note", "x"},
		{"questions", "discuss", mine.ID},
		{"questions", "withdraw", coords.ID, "--why", "x"},
		{"questions", "settle", coords.ID, "--note", "x"},
	} {
		if code, _, errOut := runQM(args...); code == 0 {
			t.Errorf("%v in an attended worker: exit 0 (%s)", args, errOut)
		}
	}
	if code, _, errOut := runQM("questions", "withdraw", mine.ID, "--why", "no longer matters"); code != 0 {
		t.Fatalf("withdrawing its own: exit %d: %s", code, errOut)
	}
	t.Setenv("QM_ATTENDED", "")
	other, _ := questions.FileBy(proj, "api-worker", questions.Draft{Title: "Again?"}, time.Now())
	if code, _, _ := runQM("questions", "withdraw", other.ID, "--why", "x"); code == 0 {
		t.Error("a quiet worker withdrew a question")
	}
}
