package watch

import (
	"context"
	"time"
)

// seenTimeout bounds the clearing of one look: a slow agterm delays the
// watch by no more.
const seenTimeout = time.Second

// quiet says whether r is a quiet worker: one qm started, not attended by
// its Record or, when it records no choice, by the config's default.
func (w *watcher) quiet(r Row) bool {
	if !r.Spawned {
		return false
	}
	if r.Attended != nil {
		return !*r.Attended
	}
	return w.o.WorkersQuiet
}

// seen has Seen clear the unseen count of the agterm rows of the quiet
// workers among rows whose state is known and that are not gone, within
// seenTimeout and the watch's own timeout (start is when it began); an
// interrupt ends it. Seen ignores its failures: the next look tries again.
func (w *watcher) seen(ctx context.Context, rows []Row, start time.Time) {
	if w.d.Seen == nil || ctx.Err() != nil {
		return
	}
	var quiet []Row
	for _, r := range rows {
		if _, known := tintState(r); known && r.State != Gone && r.Tab.Launcher == "agterm" && r.Tab.ID != "" && w.quiet(r) {
			quiet = append(quiet, r)
		}
	}
	if len(quiet) == 0 {
		return
	}
	bctx, bcancel := w.bound(ctx, start)
	defer bcancel()
	sctx, cancel := context.WithTimeout(bctx, seenTimeout)
	defer cancel()
	w.d.Seen(sctx, quiet)
}
