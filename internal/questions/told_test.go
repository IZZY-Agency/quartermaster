package questions

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A told mark is claimed once, and says who claimed it: a second claim of
// the same key and stamp is refused and names the first claimer; a new stamp
// is claimed again; Told reads them all.
func TestClaimToldOnce(t *testing.T) {
	isolate(t)
	ctx := context.Background()
	if got, err := Told(proj); err != nil || len(got) != 0 {
		t.Fatalf("no marks yet: %v, %v", got, err)
	}
	ok, by, err := ClaimTold(ctx, proj, AnswerKey("abc"), 7, ByWaiter)
	if err != nil || !ok || by != ByWaiter {
		t.Fatalf("first claim: %v, %q, %v", ok, by, err)
	}
	if ok, by, _ := ClaimTold(ctx, proj, AnswerKey("abc"), 7, ByWatch); ok || by != ByWaiter {
		t.Errorf("second claim: %v, held by %q", ok, by)
	}
	if ok, _, _ := ClaimTold(ctx, proj, DiscussionKey("abc"), 9, ByWatch); !ok {
		t.Error("the discussion's key is apart from the answer's")
	}
	got, err := Told(proj)
	if err != nil || got[AnswerKey("abc")] != (ToldMark{At: 7, By: ByWaiter}) || got[DiscussionKey("abc")] != (ToldMark{At: 9, By: ByWatch}) {
		t.Errorf("Told = %v, %v", got, err)
	}
	if _, _, err := ClaimTold(ctx, proj, AnswerKey("x"), 1, "someone"); err == nil {
		t.Error("an unknown claimer was taken")
	}
}

// Of many claims at once, one wins.
func TestClaimToldConcurrent(t *testing.T) {
	isolate(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, _, err := ClaimTold(context.Background(), proj, AnswerKey("x"), 1, ByWaiter)
			if err != nil {
				t.Error(err)
			}
			if ok {
				mu.Lock()
				won++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if won != 1 {
		t.Errorf("%d claims won, want 1", won)
	}
}

// A damaged marks file (a crash mid-write) is set aside by the next claim,
// not a failure of every claim after it.
func TestClaimToldSetsADamagedFileAside(t *testing.T) {
	dir := isolate(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".told.json"), []byte(`{"answer:a": {"at": 1,`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Told(proj); err == nil {
		t.Error("a damaged file read as marks")
	}
	later := time.Now().Add(time.Hour).UnixNano()
	ok, _, err := ClaimTold(context.Background(), proj, AnswerKey("b"), later, ByWaiter)
	if err != nil || !ok {
		t.Fatalf("claim over a damaged file: %v, %v", ok, err)
	}
	if got, err := Told(proj); err != nil || got[AnswerKey("b")].At != later {
		t.Errorf("Told = %v, %v", got, err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".told.json.bad-*")); len(m) != 1 {
		t.Errorf("damaged file not kept aside: %v", m)
	}
}

// Marks reset after damage keep a floor: a stamp from before the reset
// counts as told, so no old answer is told again; a newer one is claimed.
func TestDamagedMarksKeepOldStampsTold(t *testing.T) {
	dir := isolate(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".told.json"), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour).UnixNano()
	ok, by, err := ClaimTold(context.Background(), proj, AnswerKey("old"), old, ByWatch)
	if err != nil || ok || by != ByWaiter {
		t.Fatalf("an answer from before the reset: claimed %v, by %q, %v", ok, by, err)
	}
	marks, err := Told(proj)
	if err != nil {
		t.Fatal(err)
	}
	if _, told := marks.Get(AnswerKey("old2"), old); !told {
		t.Error("another old stamp reads as untold")
	}
	newer := time.Now().Add(time.Hour).UnixNano()
	if _, told := marks.Get(AnswerKey("new"), newer); told {
		t.Error("a stamp after the reset reads as told")
	}
	if ok, _, _ := ClaimTold(context.Background(), proj, AnswerKey("new"), newer, ByWaiter); !ok {
		t.Error("a stamp after the reset not claimed")
	}
}

// The call that sets a damaged file aside reports where it kept it, and
// only that call: the next claim reports nothing.
func TestClaimToldReportsTheResetOnce(t *testing.T) {
	dir := isolate(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".told.json"), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour).UnixNano()
	_, _, kept, err := ClaimToldReport(context.Background(), proj, AnswerKey("a"), later, ByWaiter)
	if err != nil || !strings.HasPrefix(kept, filepath.Join(dir, ".told.json.bad-")) {
		t.Fatalf("kept = %q, %v", kept, err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("the kept file is not there: %v", err)
	}
	if _, _, kept, _ := ClaimToldReport(context.Background(), proj, AnswerKey("b"), later, ByWaiter); kept != "" {
		t.Errorf("a second claim reported a reset: %q", kept)
	}
}
