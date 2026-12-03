package watch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

// An open question of the project counts like a working worker (issue #139):
// the project watch waits for its answer, and an answer is an event, reported
// once, by the first watch that sees it, with its text. A withdrawal is no
// event. A watch by name is about its workers only.

// questionKey is a question's key among the marks: no worker's session id
// has this form.
func questionKey(id string) string { return "question:" + id }

// QuestionTitleWidth is the width, in characters, of a question's title where
// a line names it among others (a check-in's line of open questions).
const QuestionTitleWidth = 40

// ErrQuestionsPending is Deps.Questions's error while the folder's reading
// still runs: nothing is known yet, so it is not noted as a failure.
var ErrQuestionsPending = errors.New("the question folder is still being read")

// readQuestions is this look's questions: the project watch's only. pending
// says no reading has come yet, since the watch began, because the folder is
// slow. A failed reading is noted once, and the last good one stands for it,
// so an open question is still waited for while the folder cannot be read; a
// reading that failed only for some files is used with the last reading's
// questions it misses.
func (w *watcher) readQuestions(ctx context.Context) (qs []questions.Question, pending bool) {
	if w.d.Questions == nil || len(w.o.Names) > 0 {
		return nil, false
	}
	qs, err := w.d.Questions(ctx)
	switch {
	case err == nil:
	case errors.Is(err, ErrQuestionsPending):
		return w.lastQs, !w.qKnown
	default:
		if ctx.Err() == nil && !w.qNoted {
			w.qNoted = true
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: questions not read: %s\n", plain.Text(err.Error()))
		}
		if qs == nil {
			return w.lastQs, false
		}
		for _, q := range w.lastQs {
			if !slices.ContainsFunc(qs, func(r questions.Question) bool { return r.ID == q.ID }) {
				qs = append(qs, q)
			}
		}
	}
	w.lastQs, w.qKnown = qs, true
	return qs, false
}

// answerStore keeps the answers' marks: Deps.Answers, else Deps.Marks.
func (w *watcher) answerStore() MarkStore {
	if w.d.Answers != nil {
		return w.d.Answers
	}
	return w.d.Marks
}

// openQuestions is the open ones among qs.
func openQuestions(qs []questions.Question) []questions.Question {
	var out []questions.Question
	for _, q := range qs {
		if q.State == questions.StateOpen {
			out = append(out, q)
		}
	}
	return out
}

// answerReported says whether q's answer is marked.
func (m Marks) answerReported(q questions.Question) bool {
	return m[questionKey(q.ID)].Answered == q.AnsweredAt.UnixNano()
}

// newAnswers is the answered questions among qs that no watch reported, in
// id order (the filing order).
func newAnswers(qs []questions.Question, marks Marks) []questions.Question {
	var out []questions.Question
	for _, q := range qs {
		if q.State == questions.StateAnswered && q.Answer != nil && !marks.answerReported(q) {
			out = append(out, q)
		}
	}
	slices.SortFunc(out, func(a, b questions.Question) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// reportAnswers claims the answers one at a time, as report does the workers'
// events: it marks one, prints it and tells the notifier, then checks ctx.
// An answer another watch claimed first is that watch's.
func (w *watcher) reportAnswers(ctx context.Context, answers []questions.Question) (int, error) {
	n := 0
	for _, q := range answers {
		if ctx.Err() != nil {
			return n, ctxEnd(ctx)
		}
		if left, ok := w.left(w.start); ok && left <= 0 {
			return n, errTimeout
		}
		claimed := false
		err := w.answerStore().Update(ctx, func(m Marks) bool {
			if m.answerReported(q) {
				return false
			}
			got := m[questionKey(q.ID)]
			got.Answered = q.AnsweredAt.UnixNano()
			m[questionKey(q.ID)] = got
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
		w.print(AnswerText(q))
		if err := w.d.Notify(ctx, answerNotice(q)); err != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: %s\n", plain.Text(err.Error()))
		}
	}
	if ctx.Err() != nil {
		return n, ctxEnd(ctx)
	}
	return n, nil
}

// AnswerText is an answer as the watch prints it: the id and the title, then
// the chosen option's number and text, the note, what the question blocked
// and its issue, each without control characters.
func AnswerText(q questions.Question) string {
	var b strings.Builder
	fmt.Fprintf(&b, "question %s answered: %s\n", plain.Line(q.ID), plain.Line(q.Title))
	a := q.Answer
	if a == nil {
		return b.String()
	}
	switch {
	case a.Choice >= 1 && a.Choice <= len(q.Options):
		fmt.Fprintf(&b, "  choice: %d. %s\n", a.Choice, plain.Line(q.Options[a.Choice-1].Text))
	default:
		b.WriteString("  choice: none, a note only\n")
	}
	if strings.TrimSpace(a.Note) != "" {
		fmt.Fprintf(&b, "  note: %s\n", indented(a.Note, "    "))
	}
	if strings.TrimSpace(q.Blocks) != "" {
		fmt.Fprintf(&b, "  blocked: %s\n", plain.Line(q.Blocks))
	}
	if strings.TrimSpace(q.Issue) != "" {
		fmt.Fprintf(&b, "  issue: %s\n", plain.Line(q.Issue))
	}
	return b.String()
}

// indented is s with each line plain and each after the first indented by
// indent; a line break at its end is dropped.
func indented(s, indent string) string {
	s = strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	parts := strings.Split(s, "\n")
	for i, l := range parts {
		parts[i] = plain.Line(l)
	}
	return strings.Join(parts, "\n"+indent)
}

// answerNotice is an answer as the notifier gets it: the id alone. The
// notifier may send it off this machine, and a question's text can hold what
// the privacy gate keeps on it.
func answerNotice(q questions.Question) string {
	return fmt.Sprintf("question %s answered", plain.Line(q.ID))
}

// plural is n and noun, with an s unless n is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// blockingOf is the blocking ones among open.
func blockingOf(open []questions.Question) []questions.Question {
	var out []questions.Question
	for _, q := range open {
		if q.Blocking {
			out = append(out, q)
		}
	}
	return out
}

// QuestionsLine is the line on the open questions a watch waits for, as a
// check-in and the start of a watch with workers show it: their count, and
// the blocking ones by id and title. "" without open questions.
func QuestionsLine(open []questions.Question) string {
	if len(open) == 0 {
		return ""
	}
	blocking := blockingOf(open)
	if len(blocking) == 0 {
		return fmt.Sprintf("qm watch: %s, none blocking\n", plural(len(open), "open question"))
	}
	names := make([]string, len(blocking))
	for i, q := range blocking {
		names[i] = fmt.Sprintf("%s (%s)", plain.Line(q.ID), cut(plain.Line(q.Title), QuestionTitleWidth))
	}
	return fmt.Sprintf("qm watch: %s, %d blocking: %s\n", plural(len(open), "open question"), len(blocking), strings.Join(names, ", "))
}

// cut is s cut to width characters, ending with an ellipsis when cut.
func cut(s string, width int) string {
	if utf8.RuneCountInString(s) <= width {
		return s
	}
	return string([]rune(s)[:width-1]) + "…"
}

// waitingForAnswers is what a watch with no worker left says it waits for.
func waitingForAnswers(open []questions.Question) string {
	s := "the answer to " + plural(len(open), "open question")
	if len(open) > 1 {
		s = "the answers to " + plural(len(open), "open question")
	}
	if n := len(blockingOf(open)); n > 0 {
		s += fmt.Sprintf(" (%d blocking)", n)
	}
	return s
}
