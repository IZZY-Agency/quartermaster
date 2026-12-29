package hooks

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/privacy"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/typesafe"
)

var errJudge = errors.New("judge unreachable")

type failingAsker struct{}

func (failingAsker) Ask(context.Context, any, map[string]typesafe.Question) (map[string]typesafe.Answer, error) {
	return nil, errJudge
}

type failingGate struct{}

func (failingGate) Gate(context.Context, string) (privacy.Result, error) {
	return privacy.Result{}, errJudge
}

// useFailingJudge makes the judgment end in an error, at Jev or at the
// privacy gate.
func useFailingJudge(t *testing.T, ask route.Asker, gate route.Gater) {
	t.Helper()
	old := jev
	jev = func(config.Config) (route.Asker, route.Gater) { return ask, gate }
	t.Cleanup(func() { jev = old })
}

// assertJudgeLogged: the failed judgment is in the log, once, under the
// hook's name.
func assertJudgeLogged(t *testing.T) {
	t.Helper()
	recs := records(t, "error")
	if len(recs) != 1 || recs[0].Rule != "ask-gate" || !strings.Contains(recs[0].Detail, errJudge.Error()) {
		t.Errorf("error records %+v, want one ask-gate with %q", recs, errJudge)
	}
}

// TestAskGateJudgmentError: a judgment that ends in an error counts as nobody
// judged, so the question-list rule decides, by its own switch; the error is
// still logged.
func TestAskGateJudgmentError(t *testing.T) {
	fails := []struct {
		name string
		ask  route.Asker
		gate route.Gater
	}{
		{"jev", failingAsker{}, &fakeGate{}},
		{"privacy gate", &fakeAsker{}, failingGate{}},
	}
	for _, f := range fails {
		for _, event := range []string{"tool", "stop"} {
			for _, c := range []struct {
				name, origin, ask, list, want string
			}{
				{"machine turn", "peer", "on", "on", questionListReason},
				{"ask gate note", "peer", "note", "on", questionListReason},
				{"owner turn", "owner", "on", "on", ""},
				{"list off", "peer", "on", "off", ""},
			} {
				t.Run(f.name+"/"+event+"/"+c.name, func(t *testing.T) {
					cfg := listSetup(t)
					cfg.Rules["ask-gate"] = c.ask
					cfg.Rules["question-list"] = c.list
					useFailingJudge(t, f.ask, f.gate)
					assertReason(t, event, fireInput(t, cfg, "ask-gate", listCall(event, c.origin, listQuestion)), c.want)
					assertJudgeLogged(t)
				})
			}
		}
	}
}

// hangingAsker and hangingGate answer only when their context ends.
type hangingAsker struct{}

func (hangingAsker) Ask(ctx context.Context, _ any, _ map[string]typesafe.Question) (map[string]typesafe.Answer, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

type hangingGate struct{}

func (hangingGate) Gate(ctx context.Context, _ string) (privacy.Result, error) {
	<-ctx.Done()
	return privacy.Result{}, ctx.Err()
}

// TestAskGateJudgmentHangs: a judge that never answers runs out of its budget
// inside the hook's deadline, and counts as a judgment that ended in an error:
// it is logged, and the question-list rule still answers in time.
func TestAskGateJudgmentHangs(t *testing.T) {
	old := hookTimeout
	// Seconds, not the milliseconds the judge needs: the reserve (a fifth) is
	// what a loaded machine has to decide and answer in.
	hookTimeout = 5 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	for _, c := range []struct {
		name, event, origin, want string
		ask                       route.Asker
		gate                      route.Gater
	}{
		{"jev, tool, machine turn", "tool", "peer", questionListReason, hangingAsker{}, &fakeGate{}},
		{"jev, stop, machine turn", "stop", "peer", questionListReason, hangingAsker{}, &fakeGate{}},
		{"privacy gate, tool, machine turn", "tool", "peer", questionListReason, &fakeAsker{}, hangingGate{}},
		{"jev, tool, owner turn", "tool", "owner", "", hangingAsker{}, &fakeGate{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := listSetup(t)
			useFailingJudge(t, c.ask, c.gate)
			assertReason(t, c.event, fireInput(t, cfg, "ask-gate", listCall(c.event, c.origin, listQuestion)), c.want)
			recs := records(t, "error")
			if len(recs) != 1 || recs[0].Rule != "ask-gate" || !strings.Contains(recs[0].Detail, context.DeadlineExceeded.Error()) {
				t.Errorf("error records %+v, want one ask-gate with the judgment's deadline", recs)
			}
		})
	}
}

// TestAskGateUnreadableTranscriptLogsOnce: the conversation the judge reads
// and the turn the list rule reads are one file, so its failure is one record.
func TestAskGateUnreadableTranscriptLogsOnce(t *testing.T) {
	cfg := listSetup(t)
	useJevState(t, jevPasses)
	in := listCall("tool", "peer", listQuestion)
	in["transcript_path"] = "testdata/none.jsonl"
	assertReason(t, "tool", fireInput(t, cfg, "ask-gate", in), "")
	if recs := records(t, "error"); len(recs) != 1 || recs[0].Rule != "ask-gate" {
		t.Errorf("error records %+v, want one ask-gate", recs)
	}
}
