package questions

import (
	"testing"
	"time"
)

// A waiter holds its asker's lock while it runs: WaiterRuns sees it, and no
// longer once it is released. A second waiter for the same asker is refused.
func TestWaiterLock(t *testing.T) {
	isolate(t)
	if WaiterRuns(proj, "api-worker") {
		t.Fatal("a waiter runs before any started")
	}
	release, err := HoldWaiter(proj, "api-worker")
	if err != nil {
		t.Fatal(err)
	}
	if !WaiterRuns(proj, "api-worker") {
		t.Error("the held waiter is not seen")
	}
	if WaiterRuns(proj, "other") {
		t.Error("another asker's waiter is seen")
	}
	if _, err := HoldWaiter(proj, "api-worker"); err == nil {
		t.Error("a second waiter for the same asker was let start")
	}
	release()
	if WaiterRuns(proj, "api-worker") {
		t.Error("a released waiter is still seen")
	}
	if _, err := HoldWaiter(proj, "../x"); err == nil {
		t.Error("a bad asker's waiter was held")
	}
}

// A lock held for a moment (the watch's or the gate's probe) is waited out:
// HoldWaiter takes it once it is free, within its bound.
func TestHoldWaiterWaitsOutAProbe(t *testing.T) {
	isolate(t)
	release, err := HoldWaiter(proj, "api-worker")
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(100 * time.Millisecond); release() }()
	again, err := HoldWaiter(proj, "api-worker")
	if err != nil {
		t.Fatalf("a lock freed after 100ms: %v", err)
	}
	again()
}
