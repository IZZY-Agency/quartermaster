package askgate

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/policy"
	"github.com/IZZY-Agency/quartermaster/internal/privacy"
	"github.com/IZZY-Agency/quartermaster/internal/typesafe"
)

type fakeAsker struct {
	nouls map[string]float64
	err   error
	mu    sync.Mutex
	state any
	asked []string
}

func (f *fakeAsker) Ask(_ context.Context, state any, qs map[string]typesafe.Question) (map[string]typesafe.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = state
	out := map[string]typesafe.Answer{}
	for id, q := range qs {
		f.asked = append(f.asked, id)
		out[id] = typesafe.Answer{Type: q.Type, Noul: f.nouls[id]}
	}
	return out, f.err
}

type fakeGate struct {
	localIf func(string) bool
	err     error
	mu      sync.Mutex
	seen    []string
}

func (g *fakeGate) Gate(_ context.Context, text string) (privacy.Result, error) {
	g.mu.Lock()
	g.seen = append(g.seen, text)
	g.mu.Unlock()
	if g.err != nil {
		return privacy.Result{}, g.err
	}
	if g.localIf != nil && g.localIf(text) {
		return privacy.Result{Local: true, Reason: "test"}, nil
	}
	return privacy.Result{Text: "gated:" + text}, nil
}

func jev(a, c, r float64) *fakeAsker {
	return &fakeAsker{nouls: map[string]float64{"answerable_from_context": a, "cheap_to_undo": c, "product_ruling": r}}
}

func TestJudgeTruthTable(t *testing.T) {
	for _, tc := range []struct {
		a, c, r float64
		deny    bool
	}{
		{0.9, 0.9, 0.1, true},
		{0.7, 0.7, 0.3, true},
		{0.9, 0.9, 0.5, false},
		{0.9, 0.9, 0.8, false},
		{0.5, 0.9, 0.1, false},
		{0.9, 0.6, 0.1, false},
	} {
		v, err := Judge(context.Background(), jev(tc.a, tc.c, tc.r), &fakeGate{}, "conv", "q?", nil)
		if err != nil {
			t.Fatal(err)
		}
		if v.Local || v.Deny() != tc.deny {
			t.Errorf("%v: local %v deny %v, want deny %v", tc, v.Local, v.Deny(), tc.deny)
		}
		if v.Answerable() != tc.a || v.Cheap() != tc.c || v.Ruling() != tc.r {
			t.Errorf("%v: answers %v", tc, v.Answers)
		}
	}
}

func TestJudgeSendsGatedTexts(t *testing.T) {
	ask, gate := jev(0, 0, 0), &fakeGate{}
	if _, err := Judge(context.Background(), ask, gate, "the conv", "the q?", nil); err != nil {
		t.Fatal(err)
	}
	st, _ := ask.state.(map[string]any)
	if st[policy.AskConversationField] != "gated:the conv" || st[policy.AskQuestionField] != "gated:the q?" {
		t.Errorf("state %v", ask.state)
	}
}

func TestJudgeLocalTextStaysHere(t *testing.T) {
	for _, private := range []string{"conv", "q?"} {
		ask := jev(0.9, 0.9, 0.1)
		gate := &fakeGate{localIf: func(s string) bool { return s == private }}
		v, err := Judge(context.Background(), ask, gate, "conv", "q?", nil)
		if err != nil {
			t.Fatal(err)
		}
		if !v.Local || v.Deny() || ask.state != nil {
			t.Errorf("%s private: local %v deny %v, asked %v", private, v.Local, v.Deny(), ask.state)
		}
	}
}

func TestJudgeErrors(t *testing.T) {
	_, err := Judge(context.Background(), jev(0.9, 0.9, 0.1), &fakeGate{err: errors.New("gate down")}, "c", "q", nil)
	if err == nil || !strings.Contains(err.Error(), "gate down") || Stage(err) != StagePrivacy {
		t.Errorf("gate error: %v, stage %q", err, Stage(err))
	}
	ask := jev(0.9, 0.9, 0.1)
	ask.err = errors.New("jev down")
	v, err := Judge(context.Background(), ask, &fakeGate{}, "c", "q", nil)
	if err == nil || v.Deny() || err.Error() != "jev down" || Stage(err) != StageJev {
		t.Errorf("ask error: err %v deny %v stage %q", err, v.Deny(), Stage(err))
	}
	if Stage(errors.New("other")) != "" {
		t.Error("stage of a foreign error")
	}
}

func TestJudgeExtraQuestions(t *testing.T) {
	ask := jev(0.1, 0.1, 0.9)
	ask.nouls["about_looks"] = 0.8
	v, err := Judge(context.Background(), ask, &fakeGate{}, "c", "q", policy.AskVisual)
	if err != nil {
		t.Fatal(err)
	}
	if v.Noul("about_looks") != 0.8 || !strings.Contains(strings.Join(ask.asked, ","), "about_looks") {
		t.Errorf("visual not asked: %v %v", ask.asked, v.Answers)
	}
	if len(ask.asked) != len(policy.AskQuestions)+len(policy.AskVisual) {
		t.Errorf("asked %v", ask.asked)
	}
}
