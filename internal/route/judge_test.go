package route

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/limits"
	"github.com/IZZY-Agency/quartermaster/internal/typesafe"
)

// The gate and Jev may quote the brief or the prompt in an error. No decision,
// forced or not, carries that text where the log takes it from; Errors keeps it
// for stderr.
func TestNoErrorTextInAnyDecision(t *testing.T) {
	const quoted = "quoted-text"
	failing := func() Asker {
		return &fakeAsker{answer: func(int) (map[string]typesafe.Answer, error) { return nil, errors.New(quoted) }}
	}
	check := func(name string, d Decision, err error, want string) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return
		}
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), quoted) {
			t.Errorf("%s: the record carries the error's text: %.300s", name, b)
		}
		if !slices.Contains(d.Reasons, want) {
			t.Errorf("%s: reasons %q, want %q", name, d.Reasons, want)
		}
		if !slices.ContainsFunc(d.Errors, func(e string) bool { return strings.Contains(e, quoted) }) {
			t.Errorf("%s: Errors %q do not hold the error's text", name, d.Errors)
		}
	}
	worker := WorkerInput{Brief: "add a page", Type: "feature", Size: "M"}
	review := ReviewInput{Prompt: "review it", Round: 1, DiffLines: 50}
	for name, c := range map[string]struct {
		ask  Asker
		gate Gater
		want string
	}{
		"gate fails": {jev("implementation", nil), &fakeGate{err: errors.New(quoted)}, "the privacy gate failed"},
		"Jev fails":  {failing(), &fakeGate{}, "Jev did not answer"},
	} {
		d, err := DecideWorker(context.Background(), worker, c.ask, c.gate, limits.ClaudeState{})
		check("worker, "+name, d, err, c.want)
		forced := worker
		forced.Force, forced.ForceWhy = tier("opus", "high"), "owner asked"
		d, err = DecideWorker(context.Background(), forced, c.ask, c.gate, limits.ClaudeState{})
		check("forced worker, "+name, d, err, "the table's pick was not judged: "+c.want)
		d, err = DecideReview(context.Background(), review, c.ask, c.gate, codexOn, limits.ClaudeState{})
		check("review, "+name, d, err, c.want)
		forcedReview := review
		forcedReview.Force = tier("fable", "max")
		d, err = DecideReview(context.Background(), forcedReview, c.ask, c.gate, codexOn, limits.ClaudeState{})
		check("forced review, "+name, d, err, c.want)
	}
}

// stuckJev answers only when its context ends, as a stalled request does.
type stuckJev struct{}

func (stuckJev) Ask(ctx context.Context, _ any, _ map[string]typesafe.Question) (map[string]typesafe.Answer, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// lateJev answers in full, but only once its context has ended: a reply read
// just before the limit and decoded after it.
type lateJev struct{}

func (lateJev) Ask(ctx context.Context, _ any, _ map[string]typesafe.Question) (map[string]typesafe.Answer, error) {
	<-ctx.Done()
	return answers("implementation", 0.9, nil), nil
}

// returns runs decide and fails the test when it does not come back.
func returns(t *testing.T, name string, decide func() (Decision, error)) Decision {
	t.Helper()
	done := make(chan Decision, 1)
	go func() {
		d, err := decide()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		done <- d
	}()
	select {
	case d := <-done:
		return d
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: the decision did not return", name)
		return Decision{}
	}
}

// Every judgment has the same time limit. Past it the pick is the one qm makes
// with Jev off, and the reason says why.
func TestEveryJudgmentIsBounded(t *testing.T) {
	defer func(d time.Duration) { judgeLimit = d }(judgeLimit)
	judgeLimit = 10 * time.Millisecond
	gate := make(stuckGate)
	defer close(gate)
	const late = "the judgment passed its 1-minute limit, so the pick is the one with Jev off"
	ctx := context.Background()
	for name, c := range map[string]struct {
		ask  Asker
		gate Gater
	}{
		"stuck gate": {jev("implementation", nil), gate},
		"stuck Jev":  {stuckJev{}, &fakeGate{}},
		"late Jev":   {lateJev{}, &fakeGate{}},
	} {
		// docs of size S: the pick with Jev off (s-light) is not the one a
		// failed judgment makes (the hint, local-error).
		worker := WorkerInput{Brief: "fix a typo", Type: "docs", Size: "S", Hint: tier("opus", "high")}
		off, err := DecideWorker(ctx, worker, nil, nil, limits.ClaudeState{})
		if err != nil {
			t.Fatal(err)
		}
		d := returns(t, name+", worker", func() (Decision, error) {
			return DecideWorker(ctx, worker, c.ask, c.gate, limits.ClaudeState{})
		})
		if d.Tier != off.Tier || d.Row != off.Row || !d.JevOff || d.Local || d.Judgments != nil || !slices.Contains(d.Reasons, late) {
			t.Errorf("%s, worker: %+v, want the pick of Jev off (%s %+v) and %q", name, d, off.Row, off.Tier, late)
		}

		forced := worker
		forced.Force, forced.ForceWhy = tier("fable", "max"), "owner asked"
		d = returns(t, name+", forced worker", func() (Decision, error) {
			return DecideWorker(ctx, forced, c.ask, c.gate, limits.ClaudeState{})
		})
		if d.Tier != *forced.Force || d.Table == nil || d.Table.Row != off.Row || d.Table.Tier != off.Tier ||
			!slices.Contains(d.Reasons, "the table's pick was not judged: "+late) {
			t.Errorf("%s, forced worker: %+v, table %+v", name, d, d.Table)
		}

		for kind, force := range map[string]*Tier{"review": nil, "forced review": tier("fable", "max")} {
			review := ReviewInput{Prompt: "review it", Round: 1, DiffLines: 50, Force: force}
			d = returns(t, name+", "+kind, func() (Decision, error) {
				return DecideReview(ctx, review, c.ask, c.gate, codexOn, limits.ClaudeState{})
			})
			if !d.JevOff || d.Local || d.Judgments != nil || !slices.Contains(d.Reasons, late) {
				t.Errorf("%s, %s: %+v", name, kind, d)
			}
			if row := d.Row; force == nil && row != "small" {
				t.Errorf("%s, %s: row %q, want the code signal's, small", name, kind, row)
			}
		}
	}
	if ctx.Err() != nil {
		t.Errorf("the caller's context ended: %v", ctx.Err())
	}
}

// A caller's own deadline is not the judgment's limit: it is a failure like any
// other, and the pick is the failed judgment's.
func TestCallersDeadlineIsNotTheLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	d := returns(t, "worker", func() (Decision, error) {
		return DecideWorker(ctx, WorkerInput{Brief: "b", Size: "M"}, stuckJev{}, &fakeGate{}, limits.ClaudeState{})
	})
	if d.Row != "local-error" || d.JevOff || !slices.Contains(d.Reasons, "Jev did not answer") {
		t.Errorf("%+v", d)
	}
}

// Reasons logged by an earlier qm may quote an error; a copy of such a
// decision takes them in fixed words.
func TestFixedReasonsOfEarlierVersions(t *testing.T) {
	got := FixedReasons([]string{
		"privacy gate failed: helper said quoted-text",
		"Jev failed: quoted-text",
		"claude.ai plugins not read: quoted-text",
		"LSP plugin gopls-lsp not loaded: open quoted-text",
		"LSP plugin gopls-lsp not loaded: not installed (inside Claude Code, run /plugin install gopls-lsp@claude-plugins-official)",
		"row s-light: type docs, size S",
	})
	want := []string{
		"the privacy gate failed",
		"Jev did not answer",
		"claude.ai plugins not read",
		"LSP plugin gopls-lsp not loaded: installed_plugins.json not read",
		"LSP plugin gopls-lsp not loaded: not installed (inside Claude Code, run /plugin install gopls-lsp@claude-plugins-official)",
		"row s-light: type docs, size S",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// Late is told by when the answer came back, against the judgment's own
// deadline, not by whether the timer has run yet; a caller's earlier deadline
// is never the limit.
func TestLateIsTheAnswersTime(t *testing.T) {
	defer func(f func() time.Time) { clock = f }(clock)
	start := time.Now()
	at := start
	clock = func() time.Time { return at }

	_, _, late, cancel := judgment(context.Background(), &fakeGate{})
	at = start.Add(judgeLimit + time.Second) // the answer came back past the limit; the timer has not run
	if !late() {
		t.Error("an answer past the limit is not late")
	}
	at = start.Add(2 * judgeLimit)
	if !late() {
		t.Error("late changed on a second call: it is the answer's time, taken once")
	}
	cancel()

	at = start
	_, _, late, cancel = judgment(context.Background(), &fakeGate{})
	cancel() // the timer may fire before the check; the answer was in time
	at = start.Add(judgeLimit - time.Second)
	if late() {
		t.Error("an answer before the limit is late")
	}

	at = start
	ctx, stop := context.WithDeadline(context.Background(), start.Add(judgeLimit/2))
	defer stop()
	_, _, late, cancel = judgment(ctx, &fakeGate{})
	defer cancel()
	at = start.Add(judgeLimit + time.Second)
	if late() {
		t.Error("the caller's earlier deadline counted as the limit")
	}
}
