package watch

import (
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

func withProblems(s Snapshot, ps ...Problem) Snapshot {
	s.Problems = ps
	return s
}

func TestProblemEndsTheWatchWithItsText(t *testing.T) {
	p := Problem{At: t0.Add(time.Minute), Name: "w", Text: "gh pr create fails without an error"}
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0)), withProblems(snap(row("w", Working, t0)), p)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "w reported a problem: gh pr create fails without an error\n") {
		t.Fatalf("out:\n%s", out)
	}
	// The notifier gets the name alone: the text stays on this machine.
	if len(f.notified) != 1 || f.notified[0] != "w reported a problem" {
		t.Errorf("notified %q", f.notified)
	}
	// Its mark is kept with the answers', apart from the workers' marks.
	if f.answers.marks[problemKey(p)].Answered != p.At.UnixNano() || f.store.updates != 0 {
		t.Errorf("answers %v, worker marks %v", f.answers.marks, f.store.marks)
	}
}

func TestProblemIsReportedOnceAcrossRestarts(t *testing.T) {
	// Recorded while no watch ran: the next watch reports it.
	p := Problem{At: t0.Add(-time.Minute), Name: "w", Text: "the brief names a missing file"}
	f := &fake{snaps: []Snapshot{withProblems(snap(row("w", Working, t0)), p)}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "w reported a problem: the brief names a missing file\n") {
		t.Fatalf("not reported:\n%s", f.out.String())
	}
	// A restarted watch does not report it again.
	again(f, withProblems(snap(row("w", Working, t0)), p), withProblems(snap(row("w", Stopped, t0.Add(time.Minute))), p))
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Contains(out, "missing file") || !strings.Contains(out, "w stopped") {
		t.Fatalf("reported twice:\n%s", out)
	}
	// The same text recorded again later is a new report.
	p2 := p
	p2.At = t0.Add(time.Hour)
	again(f, withProblems(snap(row("w", Working, t0)), p, p2))
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); strings.Count(out, "missing file") != 1 {
		t.Fatalf("a second report of the same text:\n%s", out)
	}
}

func TestProblemLines(t *testing.T) {
	for _, c := range []struct {
		p          Problem
		line, note string
	}{
		{Problem{Name: "qm-a", Text: "x\x1b[31m fails"}, "qm-a reported a problem: x[31m fails\n", "qm-a reported a problem"},
		{Problem{Name: "20261209-1", Review: true, Branch: "feature", Text: "change.diff is empty"},
			"review 20261209-1 on branch feature reported a problem: change.diff is empty\n", "review 20261209-1 reported a problem"},
		{Problem{Name: "20261209-1", Review: true, Text: "t"}, "review 20261209-1 reported a problem: t\n", "review 20261209-1 reported a problem"},
		{Problem{Text: "t"}, "a session of the project reported a problem: t\n", "a session of the project reported a problem"},
	} {
		if got := ProblemText(c.p); got != c.line {
			t.Errorf("ProblemText(%+v) = %q, want %q", c.p, got, c.line)
		}
		if got := problemNotice(c.p); got != c.note {
			t.Errorf("problemNotice(%+v) = %q, want %q", c.p, got, c.note)
		}
	}
}

// A watch by name reports its workers' problems only; the others are left
// to the project's watch.
func TestNamedWatchReportsItsWorkersProblems(t *testing.T) {
	mine := Problem{At: t0, Name: "w", Text: "mine"}
	other := Problem{At: t0, Name: "v", Text: "other"}
	f := &fake{snaps: []Snapshot{withProblems(snap(row("w", Working, t0), row("v", Working, t0)), mine, other)}}
	o := opts()
	o.Names = []string{"w"}
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "w reported a problem: mine") || strings.Contains(out, "other") {
		t.Errorf("out:\n%s", out)
	}
	if _, ok := f.answers.marks[problemKey(other)]; ok {
		t.Error("another worker's problem was marked reported")
	}
}

// A named worker marked done between two looks leaves the snapshot; its
// problem is still its watch's to report.
func TestNamedWatchReportsAProblemOfAWorkerGone(t *testing.T) {
	p := Problem{At: t0, Name: "w", Text: "the last word"}
	f := &fake{snaps: []Snapshot{snap(row("w", Working, t0)), withProblems(snap(), p)}}
	o := opts()
	o.Names = []string{"w"}
	if err := run(t, f, o); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "w reported a problem: the last word\n") {
		t.Errorf("out:\n%s", out)
	}
}

// With no worker left, a problem is still reported before the watch ends.
func TestProblemWithoutWorkers(t *testing.T) {
	f := &fake{snaps: []Snapshot{withProblems(snap(), Problem{At: t0, Name: "c", Text: "t"})}}
	if err := run(t, f, opts()); err != nil {
		t.Fatal(err)
	}
	if out := f.out.String(); !strings.Contains(out, "c reported a problem: t\n") {
		t.Errorf("out:\n%s", out)
	}
}

func TestProblemsOfProject(t *testing.T) {
	p := up.Project{ID: "p1"}
	recs := []route.Record{
		{Time: t0, Kind: "problem", UpProject: "p1", Name: "qm-a", Branch: "b", Detail: "one", ProblemKind: "task"},
		// From before qm kept the kind: a watch restarted after the upgrade
		// does not bring them up as new.
		{Time: t0, Kind: "problem", UpProject: "p1", Name: "qm-a", Detail: "old"},
		{Time: t0, Kind: "problem", Type: "review", UpProject: "p1", Name: "r0", Detail: "old review"},
		{Time: t0, Kind: "problem", UpProject: "p2", Name: "qm-b", Detail: "elsewhere", ProblemKind: "task"},
		{Time: t0, Kind: "guard", UpProject: "p1", Name: "qm-a", Detail: "no problem"},
		{Time: t0.Add(time.Second), Kind: "problem", Type: "review", UpProject: "p1", Name: "r1", Branch: "feature", Detail: "two", ProblemKind: "task"},
		// The reviewer's own surroundings: nobody is woken for it.
		{Time: t0.Add(time.Second), Kind: "problem", Type: "review", UpProject: "p1", Name: "r1", Branch: "feature", Detail: "three", ProblemKind: "environment", Cause: "sandbox-refused"},
	}
	got := Problems(p, recs)
	want := []Problem{
		{At: t0, Name: "qm-a", Branch: "b", Text: "one"},
		{At: t0.Add(time.Second), Name: "r1", Review: true, Branch: "feature", Text: "two"},
	}
	if len(got) != len(want) {
		t.Fatalf("Problems = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("problem %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
