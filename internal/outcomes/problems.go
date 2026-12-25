package outcomes

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/problem"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// Problems are the problems of the report's days, by kind (package problem).
type Problems struct {
	Task []ProblemCount
	// Environment are the reviewers' environment problems, one per cause.
	Environment []CauseCount
	Unrecorded  UnrecordedProblems
}

// CauseCount is how many environment problems had Cause, and how many reviews
// they came from.
type CauseCount struct {
	Cause          string
	Count, Reviews int
}

// UnrecordedProblems are the problems from before qm kept a problem's kind:
// their count, and the reviews and sessions they came from. Nothing guesses a
// kind from their text.
type UnrecordedProblems struct {
	Count, Reviews, Sessions int
}

// ProblemCount is one task problem of the report's days, with every time the same
// problem was reported again (problem.Key).
type ProblemCount struct {
	// Text is the latest wording.
	Text string
	// Count is the reports; Sessions the sessions they came from, by
	// repository and name (a review's id for a reviewer's; the nameless of one
	// repository count as one).
	Count, Sessions int
	// From is who reported it: session (qm problem), review, or both.
	From string
}

// countProblems counts the problem records of recs by kind.
func countProblems(recs []route.Record) Problems {
	var task, env, old []route.Record
	for _, r := range recs {
		switch {
		case r.Kind != problem.Kind:
		case r.ProblemKind == problem.Task:
			task = append(task, r)
		case r.ProblemKind == problem.Environment:
			env = append(env, r)
		default:
			old = append(old, r)
		}
	}
	return Problems{Task: groupProblems(task), Environment: countCauses(env), Unrecorded: countUnrecorded(old)}
}

// reporter is who recorded a problem, by repository and name.
func reporter(r route.Record) string {
	return r.Project + "\x00" + r.Name
}

// countCauses counts environment problems by cause: the most first, then by
// the cause's name.
func countCauses(recs []route.Record) []CauseCount {
	counts := map[string]int{}
	reviews := map[string]map[string]bool{}
	for _, r := range recs {
		if reviews[r.Cause] == nil {
			reviews[r.Cause] = map[string]bool{}
		}
		counts[r.Cause]++
		reviews[r.Cause][reporter(r)] = true
	}
	out := make([]CauseCount, 0, len(counts))
	for c, n := range counts {
		out = append(out, CauseCount{Cause: c, Count: n, Reviews: len(reviews[c])})
	}
	slices.SortFunc(out, func(a, b CauseCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Cause, b.Cause))
	})
	return out
}

// countUnrecorded counts the problem records that hold no kind.
func countUnrecorded(recs []route.Record) UnrecordedProblems {
	reviews, sessions := map[string]bool{}, map[string]bool{}
	for _, r := range recs {
		if r.Type == problem.FromReview {
			reviews[reporter(r)] = true
		} else {
			sessions[reporter(r)] = true
		}
	}
	return UnrecordedProblems{Count: len(recs), Reviews: len(reviews), Sessions: len(sessions)}
}

// groupProblems groups task problem records: most reported first, then the
// latest first.
func groupProblems(recs []route.Record) []ProblemCount {
	type group struct {
		ProblemCount
		last             time.Time
		sessions         map[string]bool
		session, reviews bool
	}
	at := map[string]*group{}
	var groups []*group
	for _, r := range recs {
		k := problem.Key(r.Detail)
		g := at[k]
		if g == nil {
			g = &group{sessions: map[string]bool{}}
			at[k] = g
			groups = append(groups, g)
		}
		g.Count++
		if !r.Time.Before(g.last) {
			g.last, g.Text = r.Time, r.Detail
		}
		g.sessions[reporter(r)] = true
		if r.Type == problem.FromReview {
			g.reviews = true
		} else {
			g.session = true
		}
	}
	slices.SortStableFunc(groups, func(a, b *group) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), b.last.Compare(a.last))
	})
	out := make([]ProblemCount, len(groups))
	for i, g := range groups {
		g.Sessions = len(g.sessions)
		switch {
		case g.session && g.reviews:
			g.From = "both"
		case g.reviews:
			g.From = "review"
		default:
			g.From = "session"
		}
		out[i] = g.ProblemCount
	}
	return out
}

// writeProblems prints the problems of the report's days: the task problems,
// then a line per cause of the environment problems, then the count of those
// without a kind; "no data" when none is recorded.
func writeProblems(w io.Writer, p Problems) {
	_, _ = fmt.Fprintln(w, "\nPROBLEMS")
	if len(p.Task) == 0 && len(p.Environment) == 0 && p.Unrecorded.Count == 0 {
		_, _ = fmt.Fprintln(w, "no data")
		return
	}
	if len(p.Task) == 0 {
		_, _ = fmt.Fprintln(w, "no task problem")
	} else {
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "COUNT\tSESSIONS\tFROM\tPROBLEM")
		for _, t := range p.Task {
			_, _ = fmt.Fprintf(tw, "%d\t%d\t%s\t%s\n", t.Count, t.Sessions, t.From, plain.Line(problem.Clean(t.Text)))
		}
		_ = tw.Flush()
	}
	if len(p.Environment) > 0 {
		_, _ = fmt.Fprintln(w)
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "COUNT\tREVIEWS\tENVIRONMENT PROBLEM")
		for _, c := range p.Environment {
			_, _ = fmt.Fprintf(tw, "%d\t%d\t%s\n", c.Count, c.Reviews, plain.Line(c.Cause))
		}
		_ = tw.Flush()
	}
	if u := p.Unrecorded; u.Count > 0 {
		var from []string
		if u.Reviews > 0 {
			from = append(from, problem.Counted(u.Reviews, "review"))
		}
		if u.Sessions > 0 {
			from = append(from, problem.Counted(u.Sessions, "session"))
		}
		_, _ = fmt.Fprintf(w, "\nkind not recorded: %s, from %s\n", problem.Counted(u.Count, "problem"), strings.Join(from, " and "))
	}
}
