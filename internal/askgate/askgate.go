// Package askgate holds the judgment of the ask gate (design 5.7), which the
// ask-gate hook rule and qm ask both run: the texts go through the privacy
// gate, then Jev answers policy.AskQuestions over them.
package askgate

import (
	"context"
	"errors"
	"maps"
	"sync"

	"github.com/IZZY-Agency/quartermaster/internal/policy"
	"github.com/IZZY-Agency/quartermaster/internal/privacy"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/typesafe"
)

// Reason is what the coordinator reads when the gate refuses a question.
const Reason = "Decide this yourself, state the decision and the reason in one line, and continue."

// Verdict is Jev's answers to a question. Local says the privacy gate kept a
// text on this machine: Jev was not asked and Answers is nil.
type Verdict struct {
	Local   bool
	Answers map[string]typesafe.Answer
}

// Noul is the answer to question id, 0 when it was not asked.
func (v Verdict) Noul(id string) float64 { return v.Answers[id].Noul }

// Answerable, Cheap and Ruling are the three judgments of the gate.
func (v Verdict) Answerable() float64 { return v.Noul("answerable_from_context") }
func (v Verdict) Cheap() float64      { return v.Noul("cheap_to_undo") }
func (v Verdict) Ruling() float64     { return v.Noul("product_ruling") }

// Deny says the question should not be asked: answerable from the context
// and cheap to undo (at or above policy.YesAt), and not a product ruling (at
// or below policy.NoAt).
func (v Verdict) Deny() bool {
	return !v.Local && v.Answers != nil &&
		v.Answerable() >= policy.YesAt && v.Cheap() >= policy.YesAt && v.Ruling() <= policy.NoAt
}

// Judge runs conv (policy.AskConversationField) and question
// (policy.AskQuestionField) through gate, at once, then asks Jev
// policy.AskQuestions and extra over them. When the gate keeps either text
// local, Jev is not asked and the Verdict is Local. A failing gate or Jev
// call is an error, never a denial.
func Judge(ctx context.Context, ask route.Asker, gate route.Gater, conv, question string, extra map[string]policy.Question) (Verdict, error) {
	// Both texts go through the gate at once; the gate bounds the helper
	// processes they share.
	fields := []string{policy.AskConversationField, policy.AskQuestionField}
	texts := []string{conv, question}
	gated := make([]privacy.Result, len(texts))
	errs := make([]error, len(texts))
	var wg sync.WaitGroup
	for i := range texts {
		wg.Go(func() { gated[i], errs[i] = gate.Gate(ctx, texts[i]) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return Verdict{}, &stageError{stage: StagePrivacy, err: err}
	}
	state := map[string]any{}
	for i, g := range gated {
		if g.Local {
			return Verdict{Local: true}, nil
		}
		state[fields[i]] = g.Text
	}
	all := maps.Clone(policy.AskQuestions)
	maps.Copy(all, extra)
	qs := make(map[string]typesafe.Question, len(all))
	for id, q := range all {
		qs[id] = typesafe.Question(q)
	}
	a, err := ask.Ask(ctx, state, qs)
	if err != nil {
		return Verdict{}, &stageError{stage: StageJev, err: err}
	}
	return Verdict{Answers: a}, nil
}

// Stages of Judge where an error can come from.
const (
	StagePrivacy = "privacy gate"
	StageJev     = "jev"
)

// stageError is an error of Judge with the stage it came from; its text is
// the cause's, unchanged.
type stageError struct {
	stage string
	err   error
}

func (e *stageError) Error() string { return e.err.Error() }
func (e *stageError) Unwrap() error { return e.err }

// Stage is the stage of Judge that err came from, "" when it is none of
// Judge's. It names the failure without its text, which may quote the
// question.
func Stage(err error) string {
	var se *stageError
	if errors.As(err, &se) {
		return se.stage
	}
	return ""
}
