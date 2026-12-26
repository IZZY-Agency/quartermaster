package watch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
)

// list keeps the project's sidebar list (Deps.List) at a check, within the
// watch's own deadline. A failure is noted once per watch, but for ErrNotNow,
// and ends nothing; the list is then left alone for tintRetry, so an agterm
// that hangs holds one check in that time, not every one.
func (w *watcher) list(ctx context.Context, start time.Time) {
	if w.d.List == nil || ctx.Err() != nil || w.d.Now().Before(w.listRetry) {
		return
	}
	lctx, cancel := w.bound(ctx, start)
	defer cancel()
	err := w.d.List(lctx)
	if err == nil || lctx.Err() != nil {
		return
	}
	w.listRetry = w.d.Now().Add(tintRetry)
	if !errors.Is(err, ErrNotNow) && !w.listNoted {
		w.listNoted = true
		_, _ = fmt.Fprintf(w.d.Err, "qm watch: note: sidebar list not updated: %s\n", plain.Text(err.Error()))
	}
}
