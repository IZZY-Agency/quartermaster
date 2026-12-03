package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

func fileTestQuestion(t *testing.T, project, title string, blocking bool) questions.Question {
	t.Helper()
	q, err := questions.File(project, questions.Draft{Title: title, Options: []questions.Option{{Text: "Keep"}, {Text: "Drop"}}, Pick: 1, Blocks: "the release", Blocking: blocking}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestWatchEndsOnAnAnswer(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	q := fileTestQuestion(t, p.ID, "Ship it", true)
	fakeClock(t, func(n int) {
		if n == 2 {
			if _, err := questions.AnswerQuestion(p.ID, q.ID, 2, "today", "terminal", time.Now()); err != nil {
				t.Error(err)
			}
		}
	})
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--interval", "1s"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	got := out.String()
	want := "question " + q.ID + " answered: Ship it\n  choice: 2. Drop\n  note: today\n  blocked: the release\n"
	if !strings.Contains(got, "waiting for the answer to 1 open question (1 blocking)") || !strings.Contains(got, want) {
		t.Fatalf("out:\n%s\nstderr:\n%s", got, errb.String())
	}
	// Reported once: the next watch has nothing to wait for.
	out.Reset()
	if code := run([]string{"watch", "--interval", "1s"}, &out, &errb); code != 0 || strings.Contains(out.String(), "answered") || !strings.Contains(out.String(), "no worker to wait for") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}

func TestWatchByNameReadsNoQuestions(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	m.worker(t, p, "w")
	liveWorker(t)
	turnHook(t, "turn-stop", "Stop")
	q := fileTestQuestion(t, p.ID, "Ship it", false)
	if _, err := questions.AnswerQuestion(p.ID, q.ID, 1, "", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	fakeClock(t, nil)
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--silent", "100000h", "--wait-start", "0s", "w"}, &out, &errb); code != 0 || strings.Contains(out.String(), "question") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}

func TestQuestionReaderIsBoundedAndNeverPilesUp(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	swap(t, &listQuestions, func(string) ([]questions.Question, []error) {
		calls.Add(1)
		<-release
		return nil, nil
	})
	swap(t, &watchQuestionsBound, 20*time.Millisecond)
	r := &questionReader{project: "p"}
	for range 3 {
		start := time.Now()
		if _, err := r.read(context.Background()); !errors.Is(err, watch.ErrQuestionsPending) {
			t.Fatalf("a hung reading gave %v", err)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("waited %v", d)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d readings started, want 1 while it hangs", n)
	}
}

func TestQuestionReaderNamesBadFiles(t *testing.T) {
	good := questions.Question{ID: "a", State: questions.StateOpen}
	swap(t, &listQuestions, func(string) ([]questions.Question, []error) {
		return []questions.Question{good}, []error{context.Canceled}
	})
	r := &questionReader{project: "p"}
	qs, err := r.read(context.Background())
	if len(qs) != 1 || err == nil {
		t.Fatalf("qs %v, err %v", qs, err)
	}
}

func TestStatusCountsOpenQuestions(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	var out, errb bytes.Buffer
	if code := run([]string{"status"}, &out, &errb); code != 0 || strings.Contains(out.String(), "\nQuestions:") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
	fileTestQuestion(t, p.ID, "One", false)
	fileTestQuestion(t, p.ID, "Two", true)
	out.Reset()
	if code := run([]string{"status"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Questions: 2 open, 1 blocking (qm questions lists them)\n") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}

func TestStatusNotesUnreadQuestionFiles(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	fileTestQuestion(t, p.ID, "One", false)
	dir, err := questions.Dir(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "zzz.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"status"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Questions: 1 open, 0 blocking (qm questions lists them)\n  note: some question files could not be read") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}

func TestWatchKeepsAnswerMarksApart(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	q := fileTestQuestion(t, p.ID, "Ship it", false)
	if _, err := questions.AnswerQuestion(p.ID, q.ID, 1, "", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	fakeClock(t, nil)
	var out, errb bytes.Buffer
	if code := run([]string{"watch"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "answered") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
	b, err := os.ReadFile(answerMarksPath(p.ID))
	if err != nil || !strings.Contains(string(b), q.ID) {
		t.Fatalf("answer marks %q, %v", b, err)
	}
	if b, _ := os.ReadFile(marksPath(p.ID)); strings.Contains(string(b), q.ID) {
		t.Fatalf("the answer in the workers' marks: %s", b)
	}
}

// watchPageProject is an upMachine project whose coordinator runs in agterm,
// with a fake agterm.
func watchPageProject(t *testing.T) (up.Project, *pageAgterm) {
	t.Helper()
	m := newUpMachine(t)
	p := m.project(t)
	p.Sessions = map[string]launch.SessionRef{upCoordID: {Launcher: "agterm", ID: "TAB-C", Name: "proj-coord"}}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGT_SOCKET", "")
	t.Setenv("AGTERM_SOCKET", "")
	fake := newPageAgterm()
	swap(t, &upAgtermCtl, launch.Agterm{Bin: "agtermctl", Run: fake.run})
	swap(t, &spawnRows, func() { t.Error("a qm was started for the rows") })
	return p, fake
}

// A row the watch could not keep in its bound is kept by a qm of its own.
func TestWatchHandsTheRowOn(t *testing.T) {
	p, fake := watchPageProject(t)
	q := fileTestQuestion(t, p.ID, "Ship it", true)
	fileTestQuestion(t, p.ID, "Still open", false)
	if code, _, e := runCmd(t, runQ, "rows"); code != 0 {
		t.Fatalf("rows: %q", e)
	}
	var spawned atomic.Int32
	swap(t, &spawnRows, func() { spawned.Add(1) })
	fake.fail = "session overlay reload"
	fake.send("TAB-C:PANE-C", `{"kind":"qm-answer","project":"`+p.ID+`","question":"`+q.ID+`","choice":1}`)
	fakeClock(t, nil)
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--interval", "1s"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "answered") {
		t.Fatalf("exit %d, out %q", code, out.String())
	}
	if spawned.Load() != 1 {
		t.Errorf("%d qm started for the rows, want 1; calls:\n%s", spawned.Load(), strings.Join(fake.calls, "\n"))
	}
}

// An answer sent from the agterm page ends a running watch, with no message
// hook: the watch collects it.
func TestWatchEndsOnAPageAnswer(t *testing.T) {
	p, fake := watchPageProject(t)
	q := fileTestQuestion(t, p.ID, "Ship it", true)
	if code, _, e := runCmd(t, runQ, "rows"); code != 0 || len(fake.rows) != 1 {
		t.Fatalf("rows: %d %q", code, e)
	}
	fakeClock(t, func(n int) {
		if n == 2 {
			fake.send("TAB-C:PANE-C", `{"kind":"qm-answer","project":"`+p.ID+`","question":"`+q.ID+`","choice":2,"note":"today"}`)
		}
	})
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--interval", "1s"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "question "+q.ID+" answered: Ship it\n  choice: 2. Drop\n  note: today") {
		t.Fatalf("out:\n%s\nstderr:\n%s", out.String(), errb.String())
	}
	if got, _ := questions.Load(p.ID, q.ID); got.Answer == nil || got.Answer.Via != "page" {
		t.Errorf("answer %+v", got.Answer)
	}
	if len(fake.mail) != 0 {
		t.Errorf("mail left: %+v", fake.mail)
	}
}

// An absent or hanging agterm changes nothing in the watch: an answer from
// a terminal still ends it, each look within its bound, and nothing more is
// said.
func TestWatchQuestionsWithoutAgterm(t *testing.T) {
	for _, mode := range []string{"fail", "hang"} {
		t.Run(mode, func(t *testing.T) {
			p, fake := watchPageProject(t)
			if mode == "fail" {
				fake.fail = "window list"
				fake.tabs = map[string][]string{}
			} else {
				fake.hang = "msg read"
			}
			swap(t, &watchCollectBound, 100*time.Millisecond)
			q := fileTestQuestion(t, p.ID, "Ship it", false)
			if err := recordMailbox(p.ID, "TAB-C:PANE-C"); err != nil { // a page was made before
				t.Fatal(err)
			}
			fakeClock(t, func(n int) {
				if n == 2 {
					if _, err := questions.AnswerQuestion(p.ID, q.ID, 1, "", "terminal", time.Now()); err != nil {
						t.Error(err)
					}
				}
			})
			start := time.Now()
			var out, errb bytes.Buffer
			if code := run([]string{"watch", "--interval", "1s"}, &out, &errb); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errb.String())
			}
			if !strings.Contains(out.String(), "question "+q.ID+" answered") || strings.Contains(errb.String(), "agterm") {
				t.Fatalf("out:\n%s\nstderr:\n%s", out.String(), errb.String())
			}
			if time.Since(start) > 3*time.Second {
				t.Errorf("took %v", time.Since(start))
			}
		})
	}
}
