package watch

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/problem"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// A task problem a session of the project recorded (qm problem) or a reviewer
// reported (a review's problems) is an event (issue #181): reported once, by
// the first watch that sees it, with its text. A watch by name reports the
// problems of its workers only. An environment problem is no event (issue
// #193): qm spawn review says it with the review's result.

// Problem is a task problem recorded in the project.
type Problem struct {
	At time.Time
	// Name is the session's name; a review's id for a reviewer's problem.
	Name   string
	Review bool
	Branch string
	Text   string
}

// Problems are the task problems among recs tied to project p, in file order.
// A record without a kind is from before qm kept it, and is left out: after an
// upgrade the watch does not bring up old problems as new ones.
func Problems(p up.Project, recs []route.Record) []Problem {
	var out []Problem
	for i := range recs {
		r := &recs[i]
		if r.Kind != problem.Kind || r.ProblemKind != problem.Task || !p.Tied(r) {
			continue
		}
		out = append(out, Problem{At: r.Time, Name: r.Name, Review: r.Type == problem.FromReview, Branch: r.Branch, Text: r.Detail})
	}
	return out
}

// problemKey is a problem's key among the marks: no worker's session id has
// this form. Its time and a hash of who said what tell two problems apart,
// those of one review included, which share a time.
func problemKey(p Problem) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(p.Name + "\x00" + p.Text))
	return "problem:" + strconv.FormatInt(p.At.UnixNano(), 10) + ":" + strconv.FormatUint(h.Sum64(), 16)
}

// newProblems is the problems among ps that no watch reported; a watch by
// name keeps those of its workers only, by the names it resolved at its
// start, so a worker that left the snapshot since keeps its problem.
func (w *watcher) newProblems(ps []Problem, marks Marks) []Problem {
	var out []Problem
	for _, p := range ps {
		if len(w.o.Names) > 0 && (p.Review || !slices.Contains(w.o.Names, p.Name)) {
			continue
		}
		if marks[problemKey(p)].Answered != p.At.UnixNano() {
			out = append(out, p)
		}
	}
	return out
}

// reportProblems claims the problems as reportAnswers claims the answers:
// one at a time, marked, printed, then told to the notifier.
func (w *watcher) reportProblems(ctx context.Context, ps []Problem) (int, error) {
	n := 0
	for _, p := range ps {
		if ctx.Err() != nil {
			return n, ctxEnd(ctx)
		}
		if left, ok := w.left(w.start); ok && left <= 0 {
			return n, errTimeout
		}
		key, at := problemKey(p), p.At.UnixNano()
		claimed := false
		err := w.answerStore().Update(ctx, func(m Marks) bool {
			if m[key].Answered == at {
				return false
			}
			m[key] = Mark{Answered: at}
			claimed = true
			return true
		})
		if err != nil {
			if ctx.Err() != nil {
				return n, ctxEnd(ctx)
			}
			// Better twice than never, as for a worker's event.
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: marks not saved: %s\n", plain.Text(err.Error()))
			claimed = true
		}
		if !claimed {
			continue
		}
		n++
		w.print(ProblemText(p))
		if err := w.d.Notify(ctx, problemNotice(p)); err != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: %s\n", plain.Text(err.Error()))
		}
	}
	if ctx.Err() != nil {
		return n, ctxEnd(ctx)
	}
	return n, nil
}

// ProblemText is a problem as the watch prints it: who reported it (a
// review with its branch), then its text, without control characters.
func ProblemText(p Problem) string {
	who := problemNotice(p)
	if p.Review && p.Branch != "" {
		who = fmt.Sprintf("review %s on branch %s reported a problem", plain.Line(p.Name), plain.Line(p.Branch))
	}
	return who + ": " + plain.Line(p.Text) + "\n"
}

// problemNotice is a problem as the notifier gets it: who reported it, without
// its text or branch, which stay on this machine as a question's text does.
func problemNotice(p Problem) string {
	switch {
	case p.Review:
		return fmt.Sprintf("review %s reported a problem", plain.Line(p.Name))
	case p.Name == "":
		return "a session of the project reported a problem"
	}
	return plain.Line(p.Name) + " reported a problem"
}
