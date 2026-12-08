package hooks

import (
	"context"
	"testing"
	"time"

	qstore "github.com/IZZY-Agency/quartermaster/internal/questions"
)

// discussed files a question of project and sets it aside to discuss.
func discussed(t *testing.T, project, title string, filed time.Time) qstore.Question {
	t.Helper()
	q, err := qstore.File(project, qstore.Draft{Title: title, Options: []qstore.Option{{Text: "yes"}, {Text: "no"}}, Pick: 1}, filed)
	if err != nil {
		t.Fatal(err)
	}
	if q, err = qstore.Discuss(context.Background(), project, q.ID, "", "page", time.Now()); err != nil {
		t.Fatal(err)
	}
	return q
}

// In a turn a machine started, the coordinator's reply that brings a question
// in discussion to the conversation passes both gates, whether Jev refuses it
// or not; a reply that names any other question is treated as before.
func TestGatesLetThroughAQuestionInDiscussion(t *testing.T) {
	for _, j := range []jevState{jevOff, jevRefuses} {
		for _, event := range []string{"tool", "stop"} {
			t.Run(event+"/"+string(j), func(t *testing.T) {
				cfg := setup(t)
				p := gateProject(t, nil)
				useJevState(t, j)
				aside := discussed(t, p.ID, "Move the row?", time.Now())
				open := fileQuestion(t, p, "Still open")
				answered := discussed(t, p.ID, "Answered since", time.Now())
				if _, err := qstore.AnswerQuestion(p.ID, answered.ID, 1, "", "page", time.Now()); err != nil {
					t.Fatal(err)
				}
				// Another project's question in discussion, filed earlier so its
				// id (the filing second) is none of this project's.
				other := discussed(t, "other-project", "Elsewhere", time.Now().Add(-time.Hour))

				call := func(id string) map[string]any {
					text := "Question " + id + " (set aside to discuss): move the row, or stop the overrides?"
					if event == "tool" {
						in := askCall(text)
						in["transcript_path"] = "testdata/turn-peer.jsonl"
						return in
					}
					in := stopCall(text, false)
					in["transcript_path"] = "testdata/turn-peer.jsonl"
					return in
				}
				if out := fireInput(t, cfg, "ask-gate", call(aside.ID)); len(out) != 0 {
					t.Errorf("a question in discussion was stopped: %s", out)
				}
				// The id inside a longer word names nothing.
				for _, word := range []string{"draft_" + aside.ID + "_note", "X" + aside.ID, aside.ID + "é"} {
					if out := fireInput(t, cfg, "ask-gate", call(word)); len(out) == 0 {
						t.Errorf("a reply with %q passed", word)
					}
				}
				for name, id := range map[string]string{"open": open.ID, "answered": answered.ID, "other project's": other.ID} {
					if out := fireInput(t, cfg, "ask-gate", call(id)); len(out) == 0 {
						t.Errorf("a reply naming the %s question %s passed", name, id)
					}
				}
			})
		}
	}
}

func TestWatchGateCountsDiscussionApart(t *testing.T) {
	cfg := setup(t)
	p := gateProject(t, nil)
	discussed(t, p.ID, "Aside", time.Now())
	out := fireInput(t, cfg, "watch-gate", gateStop(false))
	wantBlock(t, out, "1 question is in discussion", "qm watch")

	fileQuestion(t, p, "Waiting")
	out = fireInput(t, cfg, "watch-gate", gateStop(false))
	wantBlock(t, out, "1 question is open and 1 in discussion", "qm watch")
}

func TestWatchGateReasonCounts(t *testing.T) {
	for _, c := range []struct {
		unwatched, open, discussing int
		want                        string
	}{
		{0, 2, 0, "2 questions are open with no qm watch"},
		{0, 0, 2, "2 questions are in discussion with no qm watch"},
		{0, 1, 1, "1 question is open and 1 in discussion with no qm watch"},
		{1, 0, 1, "1 worker runs and 1 question is in discussion with no qm watch"},
	} {
		got := watchGateReason(c.unwatched, c.open, c.discussing)
		if len(got) < len(c.want) || got[:len(c.want)] != c.want {
			t.Errorf("watchGateReason(%d, %d, %d) = %q, want it to start %q", c.unwatched, c.open, c.discussing, got, c.want)
		}
	}
}
