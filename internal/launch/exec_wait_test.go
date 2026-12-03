package launch

import (
	"context"
	"testing"
	"time"
)

// A command whose child keeps its output open ends with its context, not
// with the child: a slow agtermctl wrapper holds no caller past its bound.
func TestExecEndsWithItsContextWhenAChildHoldsTheOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, err := Exec(ctx, "/bin/sh", "-c", "sleep 10 & sleep 10"); err == nil {
		t.Error("no error after the context ended")
	}
	if took := time.Since(began); took > execWaitDelay+time.Second {
		t.Errorf("took %v, want about %v", took, 200*time.Millisecond+execWaitDelay)
	}
}
