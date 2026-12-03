package route

import (
	"context"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/privacy"
)

// A judgment is the privacy gate and then Jev, for one decision, worker or
// review. Where it gives nothing, the decision says why in these fixed words:
// the gate's and Jev's own may quote the brief or the review prompt, which the
// decision log never holds. Those go to Decision.Errors.
const (
	reasonGateFailed = "the privacy gate failed"
	reasonJevFailed  = "Jev did not answer"
	reasonKeptLocal  = "the privacy gate kept the brief local"
	reasonLate       = "the judgment passed its 1-minute limit, so the pick is the one with Jev off"
)

// judgeLimit is how long a decision waits for its judgment. A minute leaves a
// spawn within the two minutes a coordinator's shell command usually gets. Past
// it the pick is the one qm makes with Jev off (reasonLate).
var judgeLimit = time.Minute

// clock is the time the judgment reads; tests set it.
var clock = time.Now

// judgment bounds one judgment: the context for Jev, and gate made to return
// when that context ends. late, called once the last answer is back, takes the
// time then (once: later calls give the same) and says whether it is past the
// judgment's own deadline. A caller's deadline before that one is a failure
// like any other, never the limit. The context's own timer is not what tells:
// it may fire after an answer that was in time, or not yet have fired for one
// that was not.
func judgment(ctx context.Context, gate Gater) (judge context.Context, bounded Gater, late func() bool, cancel context.CancelFunc) {
	limit := clock().Add(judgeLimit)
	judge, cancel = context.WithTimeout(ctx, judgeLimit)
	caller, hasCaller := ctx.Deadline()
	var answered *bool
	late = func() bool {
		if answered == nil {
			v := !clock().Before(limit) && (!hasCaller || !caller.Before(limit))
			answered = &v
		}
		return *answered
	}
	return judge, boundedGate{gate}, late, cancel
}

// boundedGate answers when its context ends even if the gate it wraps does not:
// a child of a killed helper can keep the helper's pipes open.
type boundedGate struct{ gate Gater }

func (g boundedGate) Gate(ctx context.Context, text string) (privacy.Result, error) {
	type answer struct {
		res privacy.Result
		err error
	}
	done := make(chan answer, 1)
	go func() {
		res, err := g.gate.Gate(ctx, text)
		done <- answer{res, err}
	}()
	select {
	case a := <-done:
		return a.res, a.err
	case <-ctx.Done():
		return privacy.Result{}, ctx.Err()
	}
}

// LSPListNotRead ends the launch note of an LSP plugin not loaded because
// Claude Code's installed_plugins.json could not be read.
const LSPListNotRead = "installed_plugins.json not read"

// FixedReasons is reasons with those an earlier qm logged with an error's text
// (which may quote the brief) put in today's fixed words. qm up applies it to
// a decision it copies, so no copy carries such text into the log again.
func FixedReasons(reasons []string) []string {
	out := make([]string, len(reasons))
	for i, r := range reasons {
		switch {
		case strings.HasPrefix(r, "privacy gate failed: "):
			r = reasonGateFailed
		case strings.HasPrefix(r, "Jev failed: "):
			r = reasonJevFailed
		case strings.HasPrefix(r, "claude.ai plugins not read: "):
			r = "claude.ai plugins not read"
		case strings.HasPrefix(r, "LSP plugin "):
			if plugin, why, ok := strings.Cut(r, " not loaded: "); ok && !strings.HasPrefix(why, "not installed ") {
				r = plugin + " not loaded: " + LSPListNotRead
			}
		}
		out[i] = r
	}
	return out
}
