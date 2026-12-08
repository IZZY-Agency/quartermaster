package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

func TestQuestionsDiscussCommand(t *testing.T) {
	proj := questionProject(t)
	now := time.Now()
	a := file(t, proj, questions.Draft{Title: "Talk about this", Options: []questions.Option{{Text: "x"}, {Text: "y"}}}, now.Add(-2*time.Hour))
	b := file(t, proj, questions.Draft{Title: "Still waiting"}, now.Add(-time.Hour))

	code, out, errOut := runQM("questions", "discuss", a.ID, "--note", "which costs less?")
	if code != 0 || !strings.Contains(out, "set aside question "+a.ID) {
		t.Fatalf("discuss: exit %d out %q err %q", code, out, errOut)
	}
	q, _ := questions.Load(proj, a.ID)
	if !q.InDiscussion() || q.Discussion.Via != "terminal" || q.Discussion.Note != "which costs less?" {
		t.Fatalf("discussion %+v", q.Discussion)
	}
	if code, _, _ := runQM("questions", "discuss"); code != 2 {
		t.Errorf("discuss without an id: exit %d, want 2", code)
	}

	// The list: the waiting one first, the one in discussion after it, marked.
	_, out, _ = runQM("questions")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], b.ID+" ") || !strings.HasPrefix(lines[1], a.ID+" ") ||
		!strings.Contains(lines[1], " discuss ") || strings.Contains(lines[0], "discuss") {
		t.Fatalf("list:\n%s", out)
	}
	// One question in full says since when, and the note.
	_, out, _ = runQM("questions", a.ID)
	for _, want := range []string{"in discussion since ", "via terminal", "discussion note: which costs less?"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
}

func TestQuestionsSettleCommand(t *testing.T) {
	proj := questionProject(t)
	now := time.Now()
	a := file(t, proj, questions.Draft{Title: "Settle me", Options: []questions.Option{{Text: "x"}, {Text: "y"}}}, now)
	b := file(t, proj, questions.Draft{Title: "Not in discussion", Options: []questions.Option{{Text: "x"}}}, now)

	code, _, errOut := runQM("questions", "settle", b.ID, "--choice", "1", "--note", "as agreed")
	if code == 0 || !strings.Contains(errOut, "qm answer") {
		t.Fatalf("settle of a question not in discussion: exit %d err %q", code, errOut)
	}
	if q, _ := questions.Load(proj, b.ID); q.State != questions.StateOpen {
		t.Fatalf("b was answered: %+v", q.Answer)
	}
	if _, err := questions.Discuss(context.Background(), proj, a.ID, "", "page", now); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runQM("questions", "settle", a.ID, "--choice", "2"); code != 2 {
		t.Errorf("settle without --note: exit %d, want 2", code)
	}
	code, out, errOut := runQM("questions", "settle", a.ID, "--choice", "2", "--note", "y, the owner said so")
	if code != 0 || !strings.Contains(out, "settled question "+a.ID) {
		t.Fatalf("settle: exit %d out %q err %q", code, out, errOut)
	}
	q, _ := questions.Load(proj, a.ID)
	if q.State != questions.StateAnswered || q.Answer.Choice != 2 || q.Answer.Via != questions.ViaConversation {
		t.Fatalf("settled %+v", q.Answer)
	}
}

// An own answer (choice 0 on a question with options) is said as such.
func TestAnswerOwnAnswerWording(t *testing.T) {
	proj := questionProject(t)
	a := file(t, proj, questions.Draft{Title: "Pick one", Options: []questions.Option{{Text: "x"}}}, time.Now())
	code, out, errOut := runQM("answer", a.ID, "--note", "neither, do z")
	if code != 0 || !strings.Contains(out, "with your own answer") {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	_, out, _ = runQM("questions", a.ID)
	if !strings.Contains(out, "answer: none of the options; the owner's own answer") {
		t.Errorf("show:\n%s", out)
	}
}

func TestStatusCountsQuestionsInDiscussion(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	fileTestQuestion(t, p.ID, "One", false)
	fileTestQuestion(t, p.ID, "Two", true)
	aside := fileTestQuestion(t, p.ID, "Three", true)
	if _, err := questions.Discuss(context.Background(), p.ID, aside.ID, "", "page", time.Now()); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"status"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Questions: 2 open, 1 blocking, 1 in discussion (qm questions lists them)\n") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}

func TestStatusShowsDiscussionAlone(t *testing.T) {
	m := newUpMachine(t)
	p := m.project(t)
	aside := fileTestQuestion(t, p.ID, "Only", false)
	if _, err := questions.Discuss(context.Background(), p.ID, aside.ID, "", "page", time.Now()); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"status"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Questions: 0 open, 0 blocking, 1 in discussion (qm questions lists them)\n") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}

func TestRowInfoCountsDiscussion(t *testing.T) {
	for c, want := range map[pageCounts]string{
		{open: 2}:                             "2 open",
		{open: 2, blocking: 1}:                "2 open, 1 blocking",
		{open: 2, discussing: 1}:              "2 open, 1 in discussion",
		{open: 0, discussing: 1}:              "none open, 1 in discussion",
		{open: 1, blocking: 1, discussing: 2}: "1 open, 1 blocking, 2 in discussion",
	} {
		if got := rowInfo(c); got != want {
			t.Errorf("rowInfo(%+v) = %q, want %q", c, got, want)
		}
	}
}

func TestQuestionsCollectDiscussion(t *testing.T) {
	proj, fake := pageProject(t)
	now := time.Now()
	a := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}}, now.Add(-time.Hour))
	b := file(t, proj, questions.Draft{Title: "b", Options: []questions.Option{{Text: "x"}}}, now)
	if _, err := questions.AnswerQuestion(proj, b.ID, 1, "", "terminal", now); err != nil {
		t.Fatal(err)
	}
	disc := func(id, note string) string {
		return fmt.Sprintf(`{"kind":"qm-discuss","project":%q,"question":%q,"note":%q}`, proj, id, note)
	}
	const box = "TAB-C:PANE-C"
	for _, m := range []string{
		disc(a.ID, "talk first"), // taken
		disc(b.ID, ""),           // answered already
		disc("zz9", ""),          // no such question
		fmt.Sprintf(`{"kind":"qm-discuss","project":%q,"question":%q,"choice":1}`, proj, a.ID), // a choice
		fmt.Sprintf(`{"kind":"qm-discuss","project":"other-project","question":%q}`, a.ID),     // another project's
	} {
		fake.send(box, m)
	}
	code, o, e := runCmd(t, runQ, "collect")
	if code != 0 {
		t.Fatalf("collect: %d %s %s", code, o, e)
	}
	q, _ := questions.Load(proj, a.ID)
	if !q.InDiscussion() || q.Discussion.Via != "page" || q.Discussion.Note != "talk first" {
		t.Fatalf("a: %+v", q.Discussion)
	}
	if !strings.Contains(o, "set aside question "+a.ID) {
		t.Errorf("stdout %q", o)
	}
	if strings.TrimSpace(e) != "qm questions collect: dropped 4 messages that were not valid answers" {
		t.Errorf("stderr %q", e)
	}
	if len(fake.mail) != 0 {
		t.Errorf("mail left %+v", fake.mail)
	}
}

// A set-aside delivered again (an acknowledgement that failed) changes
// nothing: the owner's newer note stays, and nothing is logged twice.
func TestQuestionsCollectDiscussionAgainKeepsTheRecord(t *testing.T) {
	proj, fake := pageProject(t)
	a := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}}, time.Now())
	if _, err := questions.Discuss(context.Background(), proj, a.ID, "newer, from the terminal", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	fake.send("TAB-C:PANE-C", fmt.Sprintf(`{"kind":"qm-discuss","project":%q,"question":%q,"note":"older"}`, proj, a.ID))
	if code, o, e := runCmd(t, runQ, "collect"); code != 0 || strings.Contains(o, "set aside") {
		t.Fatalf("collect: %d %q %q", code, o, e)
	}
	q, _ := questions.Load(proj, a.ID)
	if q.Discussion.Note != "newer, from the terminal" || q.Discussion.Via != "terminal" {
		t.Fatalf("discussion %+v", q.Discussion)
	}
	if len(fake.mail) != 0 {
		t.Errorf("mail left %+v", fake.mail)
	}
	for _, r := range questionRecords(t) {
		if r.Action == "discussed" {
			t.Errorf("logged: %+v", r)
		}
	}
}

// The decision log keeps the mailbox's order: set aside, then answered.
func TestQuestionsCollectLogsInMailboxOrder(t *testing.T) {
	proj, fake := pageProject(t)
	a := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}}, time.Now())
	fake.send("TAB-C:PANE-C", fmt.Sprintf(`{"kind":"qm-discuss","project":%q,"question":%q}`, proj, a.ID))
	fake.send("TAB-C:PANE-C", fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":1}`, proj, a.ID))
	if code, o, e := runCmd(t, runQ, "collect"); code != 0 {
		t.Fatalf("collect: %d %q %q", code, o, e)
	}
	var acts []string
	for _, r := range questionRecords(t) {
		acts = append(acts, r.Action)
	}
	if strings.Join(acts, ",") != "discussed,answered" {
		t.Fatalf("log order %v", acts)
	}
}
