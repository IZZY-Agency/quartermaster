package hooks

import (
	"bytes"
	"maps"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// settleTime bounds the wait for what a hook left running.
const settleTime = 30 * time.Second

// settle has the test wait, before its folders are removed, for the goroutines
// its hooks left running. A hook abandons work it has no time for (a slow write
// of a pending review), and its process's exit cuts it off; in a test it would
// go on to write into temporary folders that are being removed.
//
// The wait is a cleanup, so a stub that blocks must be released by a defer or
// a cleanup of the test itself. One still running after settleTime fails the
// test.
func settle(t *testing.T) {
	t.Helper()
	before := moduleGoroutines()
	t.Cleanup(func() {
		for end := time.Now().Add(settleTime); ; time.Sleep(time.Millisecond) {
			left := moduleGoroutines()
			maps.DeleteFunc(left, func(id, _ string) bool { _, old := before[id]; return old })
			if len(left) == 0 {
				return
			}
			if time.Now().After(end) {
				for _, stack := range left {
					t.Errorf("a goroutine of this test is still running after %v:\n%s", settleTime, stack)
				}
				return
			}
		}
	})
}

// moduleGoroutines maps the id of each goroutine this module's code started to
// its stack.
func moduleGoroutines() map[string]string {
	buf := make([]byte, 64<<10)
	for {
		if n := runtime.Stack(buf, true); n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	all := map[string]string{}
	for _, stack := range bytes.Split(buf, []byte("\n\n")) {
		s := string(stack)
		if strings.Contains(s, "\ncreated by github.com/IZZY-Agency/quartermaster/") {
			id, _, _ := strings.Cut(strings.TrimPrefix(s, "goroutine "), " ")
			all[id] = s
		}
	}
	return all
}

// The pending review's write can outlive the hook's answer; a test does not end,
// and its folders are not removed, while it can still write into them.
func TestSetupWaitsForWhatTheHookLeftRunning(t *testing.T) {
	old, oldPending := hookTimeout, keepPending
	hookTimeout = 2 * time.Second
	var wrote atomic.Bool
	keepPending = func(id string, d route.Decision, rec route.Record) error {
		time.Sleep(hookTimeout)
		err := keepPendingReview(id, d, rec)
		wrote.Store(true)
		return err
	}
	t.Cleanup(func() { hookTimeout, keepPending = old, oldPending })
	useJev(t, nil, nil)
	t.Run("review", func(t *testing.T) {
		cfg := setup(t)
		out := fireInput(t, cfg, "reviewer-model", agent(reviewRepo(t), map[string]any{"description": "code review", "prompt": "Check the diff."}))
		if len(out) == 0 || wrote.Load() {
			t.Fatalf("out = %s, written = %v; want an answer ahead of the write", out, wrote.Load())
		}
	})
	if !wrote.Load() {
		t.Error("the test ended while the hook was still writing")
	}
}
