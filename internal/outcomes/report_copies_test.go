package outcomes

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// session is worker a's record under Claude session sid, made at minute min;
// replaces is the session qm up started it in place of ("" for none).
func session(sid, replaces string, min int) route.Record {
	r := worker("a", "feature", "sonnet", "high")
	r.ClaudeSession, r.Replaces = sid, replaces
	r.Time = time.Date(2026, 12, 1, 9, min, 0, 0, time.UTC)
	return r
}

func TestRestoredWorkerCountedOnce(t *testing.T) {
	rv := review("b-a", 2, 1, 1)
	rv.Time = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	recs := []route.Record{
		session("s1", "", 0),
		session("s2", "s1", 10), // qm up replaced s1 with a fresh session
		session("s2", "", 20),   // a resume restates s2's profile: same transcript
		session("s3", "s2", 25), // and replaced again
		rv,
	}
	rep := Build(input(recs, nil))
	if len(rep.Workers) != 1 {
		t.Fatalf("workers = %d, want 1: %+v", len(rep.Workers), rep.Workers)
	}
	w := rep.Workers[0]
	// Three sessions ran (s1, s2, s3), each measured once; the restated s2 is not measured again.
	if w.Cost != 3 || rep.Total != 3 {
		t.Errorf("cost = %v, total = %v, want 3 (one per session, s2 once)", w.Cost, rep.Total)
	}
	if w.Rounds != 2 || w.Findings != 2 {
		t.Errorf("rounds, findings = %d, %d: the review after the copy belongs to the worker", w.Rounds, w.Findings)
	}
	if len(rep.Tiers) != 1 || rep.Tiers[0].Workers != 1 || rep.Tiers[0].Cost != 3 {
		t.Errorf("tiers = %+v, want one worker costing 3", rep.Tiers)
	}
}

func TestRestoredWorkerOfAnEarlierPeriodNotCounted(t *testing.T) {
	in := input([]route.Record{session("s2", "s1", 10), session("s1", "", 20)}, nil)
	in.Earlier = []route.Record{session("s1", "", 0)}
	rep := Build(in)
	if len(rep.Workers) != 0 || len(rep.Tiers) != 0 {
		t.Errorf("workers = %+v, tiers = %+v: a worker first decided before --since is not one of this period", rep.Workers, rep.Tiers)
	}
}

func TestCopyWithoutItsOriginalCountedOnce(t *testing.T) {
	rep := Build(input([]route.Record{session("s2", "s1", 10), session("s3", "s2", 20)}, nil))
	if len(rep.Workers) != 1 || rep.Workers[0].Cost != 2 {
		t.Errorf("workers = %+v, want one costing 2: the first copy stands for the unlogged original", rep.Workers)
	}
	if rows := rep.Overrides.Rows; len(rows) != 1 || rows[0].Picks != 1 {
		t.Errorf("override rows = %+v, want one pick, as in the WORKERS table", rows)
	}
}

// Two copies of one original that is logged nowhere are one worker, and so
// are they when one of them is of an earlier period.
func TestCopiesOfOneMissingOriginal(t *testing.T) {
	rep := Build(input([]route.Record{session("s2", "s1", 10), session("s3", "s1", 20)}, nil))
	if len(rep.Workers) != 1 {
		t.Errorf("workers = %d, want 1", len(rep.Workers))
	}
	in := input([]route.Record{session("s3", "s1", 20)}, nil)
	in.Earlier = []route.Record{session("s2", "s1", 10)}
	if rep := Build(in); len(rep.Workers) != 0 {
		t.Errorf("workers = %d, want 0: the worker is of the earlier period", len(rep.Workers))
	}
}

// A resume's restated record does not take the reviews of the worker that
// works on its old branch now.
func TestRestatementOwnsNoReviews(t *testing.T) {
	b := session("s9", "", 10)
	b.Name, b.Decision.Row = "b", "row-b"
	rv := review("b-a", 1, 2, 0)
	rv.Time = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	rep := Build(input([]route.Record{session("s1", "", 0), b, session("s1", "", 20), rv}, nil))
	if len(rep.Workers) != 2 || rep.Workers[1].Name != "b" || rep.Workers[1].Findings != 2 || rep.Workers[0].Findings != 0 {
		t.Errorf("workers = %+v: the review belongs to b", rep.Workers)
	}
}

// A copy qm up logged whose session never ran (no transcript) leaves the
// worker's own measurement whole, and the report says the session is missing.
func TestCopyWithoutTranscript(t *testing.T) {
	in := input([]route.Record{session("s1", "", 0), session("s2", "s1", 10)}, nil)
	in.Worker = func(r route.Record) (Transcript, bool) {
		return Transcript{Cost: 1}, r.ClaudeSession == "s1"
	}
	rep := Build(in)
	if len(rep.Workers) != 1 {
		t.Fatalf("workers = %d", len(rep.Workers))
	}
	w := rep.Workers[0]
	if !w.Resolved || !w.Priced || w.Cost != 1 || rep.UnresolvedWorkers != 0 {
		t.Errorf("worker = %+v, unresolved %d: the original's transcript stands", w, rep.UnresolvedWorkers)
	}
	if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, "1 later session") }) {
		t.Errorf("notes = %q, want one on the session with no transcript", rep.Notes)
	}
}

// The log is read in file order, and qm up's recovery can append a worker's
// own record after the copy that replaced it: both sessions are measured,
// once, as one worker that owns its reviews.
func TestReplacementLoggedBeforeItsPredecessor(t *testing.T) {
	rv := review("b-a", 1, 1, 1)
	rv.Time = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	rep := Build(input([]route.Record{session("s2", "s1", 10), session("s1", "", 0), rv}, nil))
	if len(rep.Workers) != 1 || rep.Workers[0].Cost != 2 || rep.Workers[0].Findings != 2 {
		t.Errorf("workers = %+v, want one costing 2 with the review's 2 findings", rep.Workers)
	}
}

// A replacement that never ran does not take its branch's reviews from the
// worker that works there, in the report or in the baseline.
func TestUnrunReplacementOwnsNoReviews(t *testing.T) {
	b := session("s9", "", 10)
	b.Name, b.Decision.Row = "b", "row-b"
	rv := review("b-a", 1, 2, 0)
	rv.Time = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	recs := []route.Record{session("s1", "", 0), b, session("s2", "s1", 20), rv}
	ran := func(r route.Record) bool { return r.ClaudeSession != "s2" }
	in := input(recs, nil)
	in.Worker = func(r route.Record) (Transcript, bool) { return Transcript{Cost: 1}, ran(r) }
	rep := Build(in)
	if len(rep.Workers) != 2 || rep.Workers[1].Findings != 2 || rep.Workers[0].Findings != 0 {
		t.Errorf("workers = %+v: the review belongs to b", rep.Workers)
	}
	base := ComputeBaseline(BaselineInput{Records: recs, Before: rv.Time.Add(time.Minute), Started: ran})
	// a has no read review, b has 2 findings: b alone is a sample.
	if base.Findings["feature"] != 2 {
		t.Errorf("baseline P1+P2 = %v, want b's 2", base.Findings)
	}
}
