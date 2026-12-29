package hooks

import (
	"context"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/limits"
	"github.com/IZZY-Agency/quartermaster/internal/privacy"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

type stuckGate struct{}

func (stuckGate) Gate(ctx context.Context, _ string) (privacy.Result, error) {
	<-ctx.Done()
	return privacy.Result{}, ctx.Err()
}

// budgetTimeout is the deadline of the tests below. The hook runs git before
// it judges, and a loaded machine slows it: the deadline leaves them that room.
const budgetTimeout = 6 * time.Second

// A gate that does not answer still leaves the hook time to route the Agent
// review on the code signal, within the hook's own deadline.
func TestReviewerModelRoutesWhenTheGateHangs(t *testing.T) {
	cfg := setup(t)
	old, oldJev := hookTimeout, jev
	hookTimeout = budgetTimeout
	jev = func(config.Config) (route.Asker, route.Gater) { return &fakeAsker{}, stuckGate{} }
	t.Cleanup(func() { hookTimeout, jev = old, oldJev })
	out := fireInput(t, cfg, "reviewer-model", agent(reviewRepo(t), map[string]any{"description": "code review", "prompt": "Check the diff."}))
	if len(out) == 0 {
		t.Fatal("the hook passed its deadline and left the review unrouted")
	}
	got := decode(t, out).HookSpecificOutput["updatedInput"].(map[string]any)
	if got["model"] != "sonnet" || got["effort"] != "high" {
		t.Errorf("%v, want sonnet/high (row small)", got)
	}
}

// The judgment's budget is what is left of the hook's own deadline: time spent
// before it (git, the limit file) shortens it, so a hanging gate still leaves
// the code signal's decision in time.
func TestReviewerModelBudgetIsWhatIsLeft(t *testing.T) {
	cfg := setup(t)
	old, oldJev, oldLimits := hookTimeout, jev, claudeLimits
	hookTimeout = budgetTimeout
	jev = func(config.Config) (route.Asker, route.Gater) { return &fakeAsker{}, stuckGate{} }
	claudeLimits = func() (limits.ClaudeState, error) {
		time.Sleep(budgetTimeout / 2)
		return limits.ClaudeState{}, nil
	}
	t.Cleanup(func() { hookTimeout, jev, claudeLimits = old, oldJev, oldLimits })
	out := fireInput(t, cfg, "reviewer-model", agent(reviewRepo(t), map[string]any{"description": "code review", "prompt": "Check the diff."}))
	if len(out) == 0 {
		t.Fatal("the hook passed its deadline and left the review unrouted")
	}
}

// A slow write of the pending review does not hold back the decision.
func TestReviewerModelSlowLogStillRoutes(t *testing.T) {
	cfg := setup(t)
	old, oldPending := hookTimeout, keepPending
	hookTimeout = budgetTimeout
	keepPending = func(string, route.Decision, route.Record) error {
		time.Sleep(budgetTimeout)
		return nil
	}
	t.Cleanup(func() { hookTimeout, keepPending = old, oldPending })
	useJev(t, nil, nil)
	out := fireInput(t, cfg, "reviewer-model", agent(reviewRepo(t), map[string]any{"description": "code review", "prompt": "Check the diff."}))
	if len(out) == 0 {
		t.Fatal("a slow log write left the review unrouted")
	}
}
