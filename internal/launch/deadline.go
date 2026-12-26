package launch

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// CallDeadline bounds one run of a terminal's command (agtermctl, tmux, ps)
// whose context has no deadline of its own. It is for a terminal that hangs,
// not a limit on speed: one that is slow but alive answers well within it, and
// a call ended here is taken to have no answer coming. Tests shorten it.
var CallDeadline = 30 * time.Second

// noAnswer is a run ended at CallDeadline, after that long, silent saying who
// did not answer. It says so in place of the runner's "signal: killed", which
// it still wraps.
type noAnswer struct {
	silent error
	after  time.Duration
	cause  error
}

func (e noAnswer) Error() string {
	return fmt.Sprintf("%v in %g s", e.silent, e.after.Seconds())
}

func (e noAnswer) Unwrap() []error { return []error{e.silent, e.cause} }

// bounded runs bin with args. A context without a deadline gets CallDeadline,
// and a run ended at it fails with a noAnswer of silent; a context that has a
// deadline keeps it, shorter or longer.
func bounded(ctx context.Context, silent error, run Runner, bin string, args ...string) ([]byte, error) {
	if _, ok := ctx.Deadline(); ok {
		return run(ctx, bin, args...)
	}
	after := CallDeadline
	limited, cancel := context.WithTimeout(ctx, after)
	defer cancel()
	out, err := run(limited, bin, args...)
	if err != nil && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
		err = noAnswer{silent: silent, after: after, cause: err}
	}
	return out, err
}
