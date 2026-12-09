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
// event. A question the owner set aside to discuss (#172) is an event too,
// reported once; it stays open and waited for, and the answer the
// coordinator recorded from the conversation (qm questions settle) is never
// reported back to it. A watch by name is about its workers only.

// questionKey is a question's key among the marks: no worker's session id
// has this form.
func questionKey(id string) string { return "question:" + id }

// discussionKey is the key of a question's discussion mark, apart from its
// answer's.
func discussionKey(id string) string { return "discussion:" + id }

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
		// A ruling the coordinator recorded itself (qm questions settle) is
		// no news to it: never reported, by this watch or a later one.
		if q.State == questions.StateAnswered && q.Answer != nil && q.Answer.Via != questions.ViaConversation && !marks.answerReported(q) {
			out = append(out, q)
		}
	}
	slices.SortFunc(out, func(a, b questions.Question) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// newDiscussions is the questions in discussion among qs that no watch
// reported, in id order. The mark is the discussion's first moment, which a
// second discuss keeps, so a question is reported once.
func newDiscussions(qs []questions.Question, marks Marks) []questions.Question {
	var out []questions.Question
	for _, q := range qs {
		if q.InDiscussion() && marks[discussionKey(q.ID)].Answered != q.Discussion.Since.UnixNano() {
			out = append(out, q)
		}
	}
	slices.SortFunc(out, func(a, b questions.Question) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// reportDiscussions claims the questions newly set aside as reportAnswers
// claims the answers: one at a time, marked, printed, then told to the
// notifier.
func (w *watcher) reportDiscussions(ctx context.Context, asides []questions.Question) (int, error) {
	n := 0
	for _, q := range asides {
		if ctx.Err() != nil {
			return n, ctxEnd(ctx)
		}
		if left, ok := w.left(w.start); ok && left <= 0 {
			return n, errTimeout
		}
		since := q.Discussion.Since.UnixNano()
		if !w.claimTakeover(ctx, q, questions.DiscussionKey(q.ID), since) {
			continue
		}
		claimed := false
		err := w.answerStore().Update(ctx, func(m Marks) bool {
			// Reported already, or answered since this reading (a question
			// never reopens): no discussion to bring up.
			if m[discussionKey(q.ID)].Answered == since || m[questionKey(q.ID)].Answered != 0 {
				return false
			}
			m[discussionKey(q.ID)] = Mark{Answered: since}
			claimed = true
			return true
		})
		if err != nil {
			if ctx.Err() != nil {
				return n, ctxEnd(ctx)
			}
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: marks not saved: %s\n", plain.Text(err.Error()))
			claimed = true
		}
		if !claimed {
			continue
		}
		n++
		w.print(DiscussText(q) + takeoverLine(q))
		if err := w.d.Notify(ctx, fmt.Sprintf("question %s set aside to discuss", plain.Line(q.ID))); err != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: %s\n", plain.Text(err.Error()))
		}
	}
	if ctx.Err() != nil {
		return n, ctxEnd(ctx)
	}
	return n, nil
}

// DiscussText is a question set aside as the watch prints it: the id and
// the title, the owner's note, what it blocks and its issue, then what the
// coordinator does now.
func DiscussText(q questions.Question) string {
	var b strings.Builder
	fmt.Fprintf(&b, "question %s set aside to discuss: %s\n", plain.Line(q.ID), plain.Line(q.Title))
	if d := q.Discussion; d != nil && strings.TrimSpace(d.Note) != "" {
		fmt.Fprintf(&b, "  note: %s\n", indented(d.Note, "    "))
	}
	if strings.TrimSpace(q.Blocks) != "" {
		fmt.Fprintf(&b, "  blocks: %s\n", plain.Line(q.Blocks))
	}
	if strings.TrimSpace(q.Issue) != "" {
		fmt.Fprintf(&b, "  issue: %s\n", plain.Line(q.Issue))
	}
	fmt.Fprintf(&b, "  to do: bring this question to the conversation now, in full, and record the owner's ruling with qm questions settle %s --note TEXT [--choice N]\n", plain.Line(q.ID))
	return b.String()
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
		if m, err := w.answerStore().Load(); err == nil && m.answerReported(q) {
			continue // another watch's, told already
		}
		if !w.claimTakeover(ctx, q, questions.AnswerKey(q.ID), q.AnsweredAt.UnixNano()) {
			continue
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
		w.print(AnswerText(q) + takeoverLine(q))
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
	fmt.Fprintf(&b, "question %s%s answered: %s\n", plain.Line(q.ID), ofAsker(q), plain.Line(q.Title))
	a := q.Answer
	if a == nil {
		return b.String()
	}
	switch {
	case a.Choice >= 1 && a.Choice <= len(q.Options):
		fmt.Fprintf(&b, "  choice: %d. %s\n", a.Choice, plain.Line(q.Options[a.Choice-1].Text))
	case len(q.Options) > 0:
		b.WriteString("  choice: none of the options; the owner wrote their own answer\n")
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

// ofAsker is " of NAME" for a worker's question, "" for the coordinator's.
func ofAsker(q questions.Question) string {
	if q.ByCoordinator() {
		return ""
	}
	return " of " + plain.Line(q.Asker)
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
// check-in and the start of a watch with workers show it: the count of those
// that wait for the owner and the blocking ones among them by id and title,
// then the ones in discussion by id and title. "" without open questions.
func QuestionsLine(open []questions.Question) string {
	if len(open) == 0 {
		return ""
	}
	waiting, aside := splitOpen(open)
	var s string
	switch blocking := blockingOf(waiting); {
	case len(waiting) == 0:
		s = "no question waits for the owner"
	case len(blocking) == 0:
		s = fmt.Sprintf("%s, none blocking", plural(len(waiting), "open question"))
	default:
		s = fmt.Sprintf("%s, %d blocking: %s", plural(len(waiting), "open question"), len(blocking), names(blocking))
	}
	if len(aside) > 0 {
		s += fmt.Sprintf("; %d in discussion: %s", len(aside), names(aside))
	}
	return "qm watch: " + s + "\n"
}

// splitOpen parts open questions into those that wait for the owner and
// those in discussion.
func splitOpen(open []questions.Question) (waiting, aside []questions.Question) {
	for _, q := range open {
		if q.InDiscussion() {
			aside = append(aside, q)
		} else {
			waiting = append(waiting, q)
		}
	}
	return waiting, aside
}

// names is qs by id and title, cut, joined by commas.
func names(qs []questions.Question) string {
	out := make([]string, len(qs))
	for i, q := range qs {
		out[i] = fmt.Sprintf("%s (%s)", plain.Line(q.ID), cut(plain.Line(q.Title), QuestionTitleWidth))
	}
	return strings.Join(out, ", ")
}

// cut is s cut to width characters, ending with an ellipsis when cut.
func cut(s string, width int) string {
	if utf8.RuneCountInString(s) <= width {
		return s
	}
	return string([]rune(s)[:width-1]) + "…"
}

// waitingForAnswers is what a watch with no worker left says it waits for:
// the questions that wait for the owner, then those in discussion, apart.
func waitingForAnswers(open []questions.Question) string {
	waiting, aside := splitOpen(open)
	var parts []string
	if len(waiting) > 0 {
		p := plural(len(waiting), "open question")
		if n := len(blockingOf(waiting)); n > 0 {
			p += fmt.Sprintf(" (%d blocking)", n)
		}
		parts = append(parts, p)
	}
	if len(aside) > 0 {
		parts = append(parts, plural(len(aside), "question")+" in discussion")
	}
	s := "the answer to "
	if len(open) > 1 {
		s = "the answers to "
	}
	return s + strings.Join(parts, " and ")
}
