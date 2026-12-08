package questions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// discussProject files two questions in a scratch state folder: one with
// options, one without.
func discussProject(t *testing.T) (project string, withOpts, noOpts Question) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	project = "p-discuss"
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var err error
	withOpts, err = File(project, Draft{Title: "Which one?", Options: []Option{{Text: "A"}, {Text: "B"}}, Pick: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	noOpts, err = File(project, Draft{Title: "Why?"}, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return project, withOpts, noOpts
}

func TestDiscussSetsAside(t *testing.T) {
	project, q, _ := discussProject(t)
	at := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	got, err := Discuss(context.Background(), project, q.ID, "let us talk", "page", at)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateOpen || !got.InDiscussion() {
		t.Fatalf("state %q, in discussion %v; want open and in discussion", got.State, got.InDiscussion())
	}
	d := got.Discussion
	if !d.Since.Equal(at) || d.Note != "let us talk" || d.Via != "page" {
		t.Fatalf("discussion = %+v", d)
	}
	loaded, err := Load(project, q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Discussion == nil || loaded.Discussion.Note != "let us talk" {
		t.Fatalf("not stored: %+v", loaded.Discussion)
	}
}

func TestDiscussTwiceKeepsFirstMoment(t *testing.T) {
	project, q, _ := discussProject(t)
	first := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	if _, err := Discuss(context.Background(), project, q.ID, "first", "page", first); err != nil {
		t.Fatal(err)
	}
	got, err := Discuss(context.Background(), project, q.ID, "", "terminal", first.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Discussion.Since.Equal(first) || got.Discussion.Note != "first" {
		t.Fatalf("an empty note replaced the first: %+v", got.Discussion)
	}
	got, err = Discuss(context.Background(), project, q.ID, "newer", "terminal", first.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Discussion.Since.Equal(first) || got.Discussion.Note != "newer" {
		t.Fatalf("discussion = %+v; want the first moment and the newer note", got.Discussion)
	}
}

func TestDiscussRefusesClosedQuestions(t *testing.T) {
	project, q, nq := discussProject(t)
	now := time.Now()
	if _, err := AnswerQuestion(project, q.ID, 1, "", "terminal", now); err != nil {
		t.Fatal(err)
	}
	if _, err := Withdraw(project, nq.ID, "moot", now); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{q.ID, nq.ID} {
		_, err := Discuss(context.Background(), project, id, "", "page", now)
		var se *StateError
		if !errors.As(err, &se) {
			t.Fatalf("%s: err = %v; want a StateError", id, err)
		}
	}
}

func TestDiscussRefusesBadInput(t *testing.T) {
	project, q, _ := discussProject(t)
	if _, err := Discuss(context.Background(), project, q.ID, "", "Page!", time.Now()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad via: err = %v", err)
	}
	long := strings.Repeat("x", 1<<16)
	if _, err := Discuss(context.Background(), project, q.ID, long, "page", time.Now()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("long note: err = %v", err)
	}
	if _, err := Discuss(context.Background(), project, "nope", "", "page", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: err = %v", err)
	}
}

func TestAnswerAndWithdrawInDiscussion(t *testing.T) {
	project, q, nq := discussProject(t)
	now := time.Now()
	for _, id := range []string{q.ID, nq.ID} {
		if _, err := Discuss(context.Background(), project, id, "", "page", now); err != nil {
			t.Fatal(err)
		}
	}
	a, err := AnswerQuestion(project, q.ID, 0, "my own", "page", now)
	if err != nil {
		t.Fatal(err)
	}
	if a.State != StateAnswered || a.InDiscussion() {
		t.Fatalf("answered: state %q, in discussion %v", a.State, a.InDiscussion())
	}
	w, err := Withdraw(project, nq.ID, "moot", now)
	if err != nil {
		t.Fatal(err)
	}
	if w.State != StateWithdrawn || w.InDiscussion() {
		t.Fatalf("withdrawn: state %q, in discussion %v", w.State, w.InDiscussion())
	}
	// Both still read back, with their record.
	if qs, bad := List(project); len(bad) != 0 || len(qs) != 2 {
		t.Fatalf("list: %d questions, bad %v", len(qs), bad)
	}
}

func TestSettle(t *testing.T) {
	project, q, nq := discussProject(t)
	now := time.Now()
	if _, err := Settle(context.Background(), project, q.ID, 2, "B, as we said", now); !errors.Is(err, ErrNotInDiscussion) {
		t.Fatalf("not in discussion: err = %v", err)
	}
	if _, err := Discuss(context.Background(), project, q.ID, "", "page", now); err != nil {
		t.Fatal(err)
	}
	if _, err := Settle(context.Background(), project, q.ID, 2, "  ", now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no note: err = %v", err)
	}
	if _, err := Settle(context.Background(), project, q.ID, 3, "C", now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad choice: err = %v", err)
	}
	got, err := Settle(context.Background(), project, q.ID, 2, "B, as we said", now)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateAnswered || got.Answer.Choice != 2 || got.Answer.Via != ViaConversation || got.Answer.Note != "B, as we said" {
		t.Fatalf("settled = %+v %+v", got.State, got.Answer)
	}
	// A question without options is settled with the note alone.
	if _, err := Discuss(context.Background(), project, nq.ID, "", "terminal", now); err != nil {
		t.Fatal(err)
	}
	if _, err := Settle(context.Background(), project, nq.ID, 0, "because", now); err != nil {
		t.Fatal(err)
	}
}

func TestSortPutsDiscussionAfterOpen(t *testing.T) {
	project, q, nq := discussProject(t)
	now := time.Now()
	blocking, err := File(project, Draft{Title: "Blocking", Blocking: true}, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// The oldest and the blocking one go to discussion.
	for _, id := range []string{q.ID, blocking.ID} {
		if _, err := Discuss(context.Background(), project, id, "", "page", now); err != nil {
			t.Fatal(err)
		}
	}
	qs, _ := List(project)
	Sort(qs)
	var ids []string
	for _, x := range qs {
		ids = append(ids, x.ID)
	}
	want := []string{nq.ID, blocking.ID, q.ID}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("order %v; want %v", ids, want)
	}
}

// A question file written by 0.6.3 has no discussion field; it still reads,
// and the field is written only once it is set.
func TestFileOf063StillReads(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	project := "p-old"
	dir, err := EnsureDir(project)
	if err != nil {
		t.Fatal(err)
	}
	old := `{
  "v": 1,
  "id": "0abc123",
  "project": "p-old",
  "created": "2026-12-01T10:00:00Z",
  "title": "Old question",
  "context": "",
  "options": [{"text": "A"}],
  "pick": 1,
  "pick_reason": "",
  "blocks": "",
  "blocking": false,
  "visual": false,
  "link": "",
  "issue": "",
  "state": "open"
}
`
	if err := os.WriteFile(filepath.Join(dir, "0abc123.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	q, err := Load(project, "0abc123")
	if err != nil {
		t.Fatal(err)
	}
	if q.InDiscussion() {
		t.Fatal("an old file reads as in discussion")
	}
	if _, err := AnswerQuestion(project, "0abc123", 1, "", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "0abc123.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "discussion") {
		t.Fatalf("the field is written though never set:\n%s", b)
	}
}

func TestCheckRefusesBadDiscussion(t *testing.T) {
	q := Question{V: 1, ID: "0abc123", Project: "p", Created: time.Now(), Title: "T", Options: []Option{}, State: StateOpen}
	q.Discussion = &Discussion{Via: "page"}
	if q.check() == nil {
		t.Fatal("a discussion without its moment passes")
	}
	q.Discussion = &Discussion{Since: time.Now(), Via: "Bad Via"}
	if q.check() == nil {
		t.Fatal("a bad via passes")
	}
	q.Discussion = &Discussion{Since: time.Now(), Via: "page"}
	if err := q.check(); err != nil {
		t.Fatal(err)
	}
}
