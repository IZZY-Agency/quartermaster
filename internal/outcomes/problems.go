package outcomes

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/problem"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// ProblemCount is one problem of the report's days, with every time the same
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

// countProblems groups the problem records of recs: most reported first, then
// the latest first.
func countProblems(recs []route.Record) []ProblemCount {
	type group struct {
		ProblemCount
		last             time.Time
		sessions         map[string]bool
		session, reviews bool
	}
	at := map[string]*group{}
	var groups []*group
	for _, r := range recs {
		if r.Kind != problem.Kind {
			continue
		}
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
		g.sessions[r.Project+"\x00"+r.Name] = true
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

// writeProblems prints the problems of the report's days; "no data" when none
// is recorded.
func writeProblems(w io.Writer, problems []ProblemCount) {
	_, _ = fmt.Fprintln(w, "\nPROBLEMS")
	if len(problems) == 0 {
		_, _ = fmt.Fprintln(w, "no data")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "COUNT\tSESSIONS\tFROM\tPROBLEM")
	for _, p := range problems {
		_, _ = fmt.Fprintf(tw, "%d\t%d\t%s\t%s\n", p.Count, p.Sessions, p.From, plain.Line(problem.Clean(p.Text)))
	}
	_ = tw.Flush()
}
