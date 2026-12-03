package questions

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// AnswerQuestionCtx gives up on a held lock when ctx ends, and that is not
// a definite refusal; a bad answer is.
func TestAnswerQuestionCtx(t *testing.T) {
	dir := isolate(t)
	q, err := File(proj, draft(), t0)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := LockFile(context.Background(), filepath.Join(dir, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err = AnswerQuestionCtx(ctx, proj, q.ID, 1, "", "page", t0)
	cancel()
	unlock()
	if err == nil || Definite(err) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("held lock: %v, definite %v", err, Definite(err))
	}
	for _, c := range []struct {
		id     string
		choice int
		note   string
	}{
		{q.ID, 9, ""}, {q.ID, 0, ""}, {"BAD", 1, ""}, {"zz9", 1, ""}, {q.ID, 1, string(make([]byte, 5000))},
	} {
		if _, err := AnswerQuestion(proj, c.id, c.choice, c.note, "page", t0); !Definite(err) {
			t.Errorf("%+v: %v is not definite", c, err)
		}
	}
	if _, err := AnswerQuestion(proj, q.ID, 1, "", "page", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := AnswerQuestion(proj, q.ID, 1, "", "page", t0); !Definite(err) {
		t.Errorf("answered twice: %v is not definite", err)
	}
}
