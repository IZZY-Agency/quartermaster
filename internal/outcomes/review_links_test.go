package outcomes

import (
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// linkDay is the day of the reviews below; runID names one that began at min
// minutes past ten.
var linkDay = time.Date(2026, 1, 12, 10, 0, 0, 0, time.UTC)

func at(min int) time.Time { return linkDay.Add(time.Duration(min) * time.Minute) }

func runID(min int) string { return at(min).Format("20060102-150405") + "-abcdef" }

// onMain is a worker spawned on main at min, in session s-name.
func onMain(name string, min int) route.Record {
	r := worker(name, "feature", "opus", "high")
	r.Branch, r.Time, r.ClaudeSession = "main", at(min), "s-"+name
	return r
}

// ran is the Record qm spawn review writes, with one P1: named by the run id
// of its start and logged when it ends, five minutes later.
func ran(min, round int, session, url string) route.Record {
	r := review("feat", round, 1, 0)
	r.Name, r.Time, r.Session, r.PRURL = runID(min), at(min+5), session, url
	return r
}

// linked builds the report of recs; every worker's session has a transcript.
func linked(earlier, recs []route.Record) (map[string]Worker, Report) {
	in := input(recs, nil)
	in.Earlier = earlier
	in.Worker = func(r route.Record) (Transcript, bool) {
		return Transcript{Session: r.ClaudeSession}, true
	}
	rep := Build(in)
	out := map[string]Worker{}
	for _, w := range rep.Workers {
		out[w.Name] = w
	}
	return out, rep
}

// prU is a pull request in its one form.
const prU = "https://github.com/o/r/pull/1"

// wantOwner checks that owner, "" for none, has the one review and no other
// worker of ws has it.
func wantOwner(t *testing.T, what string, ws map[string]Worker, owner string) {
	t.Helper()
	for name, w := range ws {
		want := 0
		if name == owner {
			want = 1
		}
		if w.Rounds != want || w.Findings != want || w.FindingsUnknown != (want == 0) {
			t.Errorf("%s: %s has %d rounds, %d findings; want the review with %q", what, name, w.Rounds, w.Findings, owner)
		}
	}
}

// One owner per review: the session on the Record, then the branch.
func TestOneOwnerPerReview(t *testing.T) {
	branch := onMain("branch", 2)
	branch.Branch = "feat"
	workers := []route.Record{onMain("session", 0), branch}
	for _, c := range []struct{ name, session, owner string }{
		{"a worker on main ran it", "s-session", "session"},
		{"a coordinator ran it", "s-coord", "branch"},
		{"an older Record names no session", "", "branch"},
	} {
		ws, _ := linked(nil, append(workers[:2:2], ran(10, 1, c.session, "")))
		wantOwner(t, c.name, ws, c.owner)
	}
}

// A worker that took the branch over while the review ran did not write what
// was reviewed.
func TestBranchReadAtReviewStart(t *testing.T) {
	a, b := onMain("a", 0), onMain("b", 12)
	a.Branch, b.Branch = "feat", "feat"
	ws, _ := linked(nil, []route.Record{a, b, ran(10, 1, "", "")}) // ended at 15
	wantOwner(t, "reused branch", ws, "a")
}

// What a worker of before --since ran is its own, not the one's that has the
// branch now.
func TestReviewOfEarlierWorkerIsNotGivenAway(t *testing.T) {
	now := onMain("now", 0)
	now.Branch = "feat"
	ws, rep := linked([]route.Record{onMain("old", -60)}, []route.Record{now, ran(10, 1, "s-old", "")})
	wantOwner(t, "earlier worker", ws, "")
	if rep.ReviewsLinked != 0 || rep.ReviewsUnlinked != 1 {
		t.Errorf("linked %d, not %d; want 0 and 1", rep.ReviewsLinked, rep.ReviewsUnlinked)
	}
}

// A worker restored in a fresh session owns what that session ran.
func TestRestoredSessionOwnsItsReviews(t *testing.T) {
	again := onMain("a2", 5)
	again.Replaces = "s-a"
	ws, _ := linked(nil, []route.Record{onMain("a", 0), again, ran(10, 1, "s-a2", "")})
	wantOwner(t, "by the later session", ws, "a")
}

func TestAgentReviewLinkedBySession(t *testing.T) {
	r := agentReview("feat", 1)
	r.Session, r.Time = "s-a", at(10)
	ws, _ := linked(nil, []route.Record{onMain("a", 0), r})
	if w := ws["a"]; w.Rounds != 1 || !w.FindingsUnknown {
		t.Errorf("worker = %+v, want one round, findings unread", w)
	}
}

func TestReviewsLinkedAreCounted(t *testing.T) {
	_, rep := linked(nil, []route.Record{onMain("a", 0), ran(10, 1, "s-a", ""), ran(20, 2, "s-a", ""), ran(30, 1, "s-coord", "")})
	if got := written(rep); !strings.Contains(got, "reviews of the period: 2 linked to a worker above, 1 not linked") {
		t.Errorf("output:\n%s", got)
	}
	_, rep = linked(nil, []route.Record{onMain("a", 0)})
	if got := written(rep); strings.Contains(got, "reviews of the period") {
		t.Errorf("the line is printed with no review:\n%s", got)
	}
}

// The baseline's findings medians link reviews as the report does.
func TestBaselineLinksBySession(t *testing.T) {
	b := ComputeBaseline(BaselineInput{Records: []route.Record{onMain("a", 0), ran(10, 1, "s-a", "")}, Before: at(60)})
	if !b.HasFindings || b.Findings["feature"] != 1 {
		t.Errorf("findings = %v, want the review's 1", b.Findings)
	}
}

// The review's own record of its start is used over its run id, which holds
// whole seconds: a worker spawned within that second is found.
func TestReviewStartOfTheRecord(t *testing.T) {
	a := onMain("a", 0)
	a.Branch, a.Time = "feat", at(10).Add(100*time.Millisecond)
	r := ran(10, 1, "", "")
	r.Started = at(10).Add(900 * time.Millisecond)
	ws, _ := linked(nil, []route.Record{a, r})
	wantOwner(t, "within the second", ws, "a")
}

// Two records without a branch are not on the same one.
func TestNoBranchMatchesNone(t *testing.T) {
	a, r := onMain("a", 0), ran(10, 1, "", "")
	a.Branch, r.Branch = "", ""
	ws, rep := linked(nil, []route.Record{a, r})
	wantOwner(t, "no branch", ws, "")
	if rep.ReviewsUnlinked != 1 {
		t.Errorf("not linked: %d, want 1", rep.ReviewsUnlinked)
	}
}

// A review of a range that ends off the branch is linked by session only.
func TestRangeOffTheBranchIsNotPlacedByIt(t *testing.T) {
	a, b := onMain("a", 0), onMain("b", 1)
	a.Branch = "feat"
	r := ran(10, 1, "", "")
	r.OffBranch = true
	ws, _ := linked(nil, []route.Record{a, b, r})
	wantOwner(t, "by the branch", ws, "")
	r.Session = "s-b"
	ws, _ = linked(nil, []route.Record{a, b, r})
	wantOwner(t, "by its session", ws, "b")
}

// A replacement that never launched takes no review over, though a transcript
// with its name is found: that one is another session's.
func TestReplacementFoundByNameOnlyDidNotStart(t *testing.T) {
	a, b, again := onMain("a", 0), onMain("b", 2), onMain("a", 5)
	a.Branch, b.Branch, again.Branch = "feat", "feat", "feat"
	again.ClaudeSession, again.Replaces = "s-never", "s-a"
	in := input([]route.Record{a, b, again, ran(10, 1, "", "")}, nil)
	in.Worker = func(r route.Record) (Transcript, bool) {
		if r.ClaudeSession == "s-never" {
			return Transcript{Session: "s-namesake"}, true
		}
		return Transcript{Session: r.ClaudeSession}, true
	}
	ws := Build(in).Workers
	if ws[0].Rounds != 0 || ws[1].Rounds != 1 {
		t.Errorf("rounds: a %d, b %d; want the review with b, which ran", ws[0].Rounds, ws[1].Rounds)
	}
}

// A reviewer session that runs a review ran it, whoever has the branch.
func TestReviewerSessionOwnsWhatItRan(t *testing.T) {
	rev, branch := onMain("rev", 0), onMain("branch", 2)
	rev.Type, branch.Branch = reviewerType, "feat"
	for name, c := range map[string]struct{ earlier, recs []route.Record }{
		"of the period": {nil, []route.Record{rev, branch, ran(10, 1, "s-rev", "")}},
		"of before it":  {[]route.Record{rev}, []route.Record{branch, ran(10, 1, "s-rev", "")}},
	} {
		ws, _ := linked(c.earlier, c.recs)
		if w := ws["branch"]; w.Rounds != 0 {
			t.Errorf("%s: the branch's worker has the reviewer's review: %+v", name, w)
		}
		if w, ok := ws["rev"]; ok && w.Rounds != 1 {
			t.Errorf("%s: reviewer = %+v, want the round", name, w)
		}
	}
}

// One report asks gh about a pull request once, however its address is written.
func TestOneLookupPerPullRequest(t *testing.T) {
	in := input([]route.Record{onMain("a", 0), onMain("b", 1)}, nil)
	in.Worker = func(r route.Record) (Transcript, bool) {
		u := prU
		if r.Name == "b" {
			u = "https://github.com/O/R/pull/1"
		}
		return Transcript{Session: r.ClaudeSession, PRURLs: []string{u}}, true
	}
	var asked []string
	in.PR = func(u string) (PR, bool) {
		asked = append(asked, u)
		return PR{Additions: 3}, true
	}
	rep := Build(in)
	if len(asked) != 1 || rep.Workers[0].Lines != 3 || rep.Workers[1].Lines != 3 {
		t.Errorf("asked %v, workers %+v; want one lookup for both", asked, rep.Workers)
	}
}

// Tiers of models and efforts qm does not know keep one order too.
func TestTiersInOneOrder(t *testing.T) {
	var recs []route.Record
	for _, m := range []string{"new-b", "haiku", "new-a"} {
		for _, e := range []string{"y", "low", "x"} {
			recs = append(recs, worker(m+e, "feature", m, e))
		}
	}
	want := "haiku/low haiku/x haiku/y new-a/low new-a/x new-a/y new-b/low new-b/x new-b/y"
	for range 20 {
		var got []string
		for _, r := range Build(input(recs, nil)).Tiers {
			got = append(got, r.Tier.Model+"/"+r.Tier.Effort)
		}
		if strings.Join(got, " ") != want {
			t.Fatalf("tiers = %v, want %s", got, want)
		}
	}
}

// A session with a worker Record is never listed as a coordinator, also when it
// was a worker before the period and qm up adopted it as one later: its cost in
// the period is then in neither table.
func TestEarlierWorkerAdoptedAsCoordinatorIsInNeitherTable(t *testing.T) {
	// It logged a guard Record as a worker, and was adopted afterwards.
	logged := route.Record{Kind: "guard", Rule: "read-budget", Action: "denied", Session: "s-a", Time: at(2)}
	adopted := route.Record{Kind: "up", Action: route.AdoptAction, Detail: route.CoordinatorRole, ClaudeSession: "s-a", Time: at(5)}
	in := input([]route.Record{logged, adopted}, nil)
	in.Earlier, in.Since = []route.Record{onMain("a", -60)}, at(0)
	in.Session = func(id string) (Transcript, bool) {
		return Transcript{Session: id, Cost: 3, LastReply: at(10)}, true
	}
	rep := Build(in)
	if len(rep.Workers) != 0 || len(rep.Coordinators) != 0 {
		t.Errorf("workers %+v, coordinators %+v, want neither", rep.Workers, rep.Coordinators)
	}
}
