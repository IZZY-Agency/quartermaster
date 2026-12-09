package watch

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

// An attended worker's question (#186) is its asker's while the asker
// waits for it: its qm questions wait runs (and the worker is not gone), or
// it is in a turn (working, or silent in a long call), at the end of which
// its stop gate starts a wait. The waiter takes the answer, or the
// set-aside, and tells the worker, so the project watch neither ends on it
// nor reports it. Once a waiter told the worker an answer, the watch prints
// the ruling once, for the coordinator to know, and does not end on it. A
// question no one waits for (the asker stopped, ended, or was resumed idle
// after a restart) and that no waiter told is the coordinator's, reported as
// its own are, with who asked; the watch claims it told first (ByWatch), so
// a wait started later does not repeat it, and a claim the watch made and
// did not report is reported by the next look. A set-aside told to its
// asker stays in the asker's conversation while the asker lives; once it is
// gone the set-aside is the coordinator's.

// rulingKey is the mark of a worker's answer the watch printed for the
// coordinator to know: apart from questionKey, which an answer the
// coordinator acts on takes.
func rulingKey(id string) string { return "ruling:" + id }

// askersOf is, by session name, the workers among rows that wait for their
// questions (a waiter of theirs runs and they are not gone, or they are in a
// turn) and those that live (any state but gone). The asker is matched by
// its full name: the name qm ask recorded.
func (w *watcher) askersOf(rows []Row) (waiting, alive map[string]bool) {
	waiting, alive = map[string]bool{}, map[string]bool{}
	for _, r := range rows {
		if r.State == Gone {
			continue
		}
		alive[r.Name] = true
		if r.State == Working || r.State == Silent || (w.d.Waiter != nil && w.d.Waiter(r.Name)) {
			waiting[r.Name] = true
		}
	}
	return waiting, alive
}

// coordinatorsQuestions is the questions among qs the coordinator answers
// for: its own, and a worker's that no one waits for and no waiter told, or
// that a watch claimed. told is the project's told marks (none when they
// cannot be read: a question is then the asker's while it waits, the
// coordinator's after). It sets w.orphans.
func (w *watcher) coordinatorsQuestions(ctx context.Context, qs []questions.Question, rows []Row) (mine []questions.Question, told questions.ToldMarks) {
	w.orphans = nil
	if !slices.ContainsFunc(qs, func(q questions.Question) bool { return !q.ByCoordinator() }) {
		return qs, nil
	}
	if w.d.Told != nil {
		if t, err := w.d.Told(ctx); err == nil {
			told = t
		} else if ctx.Err() == nil {
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: told marks not read: %s\n", plain.Text(err.Error()))
		}
	}
	waiting, alive := w.askersOf(rows)
	for _, q := range qs {
		if !q.ByCoordinator() {
			var key string
			var stamp int64
			switch {
			case q.State == questions.StateAnswered && q.Answer != nil:
				key, stamp = questions.AnswerKey(q.ID), q.AnsweredAt.UnixNano()
			case q.InDiscussion():
				key, stamp = questions.DiscussionKey(q.ID), q.Discussion.Since.UnixNano()
			default:
				continue // open and waiting, or withdrawn: nothing to report
			}
			t, isTold := told.Get(key, stamp)
			switch {
			case isTold && t.By == questions.ByWatch:
				// The coordinator's: reported unless marked.
			case isTold && q.InDiscussion() && !alive[q.Asker]:
				// Told to an asker that is gone: no one discusses it.
				if w.orphans == nil {
					w.orphans = map[string]bool{}
				}
				w.orphans[q.ID] = true
			case isTold:
				continue // told to its asker
			case waiting[q.Asker]:
				continue // its waiter tells it
			}
		}
		mine = append(mine, q)
	}
	return mine, told
}

// newRulings is the workers' answered questions the coordinator has not
// been shown: told to their asker by its waiter, or recorded in the asker's
// conversation (qm questions settle) on a set-aside the coordinator was not
// given, and not yet marked, in id order.
func newRulings(qs []questions.Question, told questions.ToldMarks, marks Marks) []questions.Question {
	var out []questions.Question
	for _, q := range qs {
		if q.ByCoordinator() || q.State != questions.StateAnswered || q.Answer == nil {
			continue
		}
		at := q.AnsweredAt.UnixNano()
		t, isTold := told.Get(questions.AnswerKey(q.ID), at)
		byWaiter := isTold && t.By == questions.ByWaiter
		settled := q.Answer.Via == questions.ViaConversation && marks[discussionKey(q.ID)].Answered == 0
		if !byWaiter && !settled {
			continue
		}
		// An answer the coordinator was given as its own (a takeover) is no
		// ruling to show it again.
		if marks[rulingKey(q.ID)].Answered != at && !marks.answerReported(q) {
			out = append(out, q)
		}
	}
	slices.SortFunc(out, func(a, b questions.Question) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// reportRulings prints each ruling once across watches, marked first, and
// neither notifies nor ends the watch: the worker acts on it.
func (w *watcher) reportRulings(ctx context.Context, rulings []questions.Question) error {
	for _, q := range rulings {
		if ctx.Err() != nil {
			return ctxEnd(ctx)
		}
		at, claimed := q.AnsweredAt.UnixNano(), false
		err := w.answerStore().Update(ctx, func(m Marks) bool {
			if m[rulingKey(q.ID)].Answered == at {
				return false
			}
			m[rulingKey(q.ID)] = Mark{Answered: at}
			claimed = true
			return true
		})
		if err != nil {
			if ctx.Err() != nil {
				return ctxEnd(ctx)
			}
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: marks not saved: %s\n", plain.Text(err.Error()))
			continue // better never than on every look: it asks nothing
		}
		if claimed {
			w.print(AnswerText(q) + fmt.Sprintf("  told: %s, which acts on it; nothing for you to do\n", plain.Line(q.Asker)))
		}
	}
	return nil
}

// takeoverLine is what the coordinator reads under a worker's question that
// became its own: the asker no longer waits for it.
func takeoverLine(q questions.Question) string {
	if q.ByCoordinator() {
		return ""
	}
	return fmt.Sprintf("  asker: %s no longer waits for it; the question is yours\n", plain.Line(q.Asker))
}

// claimTakeover claims a worker's question told for the watch (key, stamp)
// before the watch reports it as the coordinator's: false when a waiter
// holds it, and the watch leaves it. The coordinator's own questions, an
// orphaned set-aside, a mark a watch holds (this one's cut-short claim, or
// another watch's: the answer marks keep it once) and a claim that fails go
// on.
func (w *watcher) claimTakeover(ctx context.Context, q questions.Question, key string, stamp int64) bool {
	if q.ByCoordinator() || w.orphans[q.ID] || w.d.ClaimTold == nil {
		return true
	}
	claimed, holder, err := w.d.ClaimTold(ctx, key, stamp)
	if err != nil {
		if ctx.Err() == nil {
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: told marks not saved: %s\n", plain.Text(err.Error()))
		}
		return true
	}
	return claimed || holder == questions.ByWatch
}
