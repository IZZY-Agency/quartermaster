package outcomes

import (
	"fmt"
	"io"
	"strconv"
	"text/tabwriter"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// softeningGuards are the guards that soften after repeated denials; their
// every denial and note is a kind "guard" record.
var softeningGuards = []string{"read-budget", "raw-launch-gate"}

// softenAfter is the denials in one phase after which a guard softens (the
// hooks' own constant).
const softenAfter = 3

// GuardCount is what one softening guard did in the report's days.
type GuardCount struct {
	Rule                                 string
	Denials, Notes, Softenings, Sessions int
	// Fired: a denial or a note is recorded. Records written before every
	// denial and note was logged hold only softenings, so without one the
	// denials and notes are unknown, not 0.
	Fired bool
	// Recorded: the rule has any record at all; without one every figure is
	// unknown.
	Recorded bool
	// Unlogged counts the softenings with no denials logged behind them: a
	// softening follows three logged denials of its rule in its session, so
	// these predate that logging, and Denials and Notes are a lower bound.
	Unlogged int
}

// countGuards counts the denials, notes and softenings of each softening
// guard, and the sessions they came from.
func countGuards(recs []route.Record) []GuardCount {
	out := make([]GuardCount, len(softeningGuards))
	at := map[string]int{}
	sessions := make([]map[string]bool, len(softeningGuards))
	// denied and softened count per rule and session.
	denied := make([]map[string]int, len(softeningGuards))
	softened := make([]map[string]int, len(softeningGuards))
	for i, r := range softeningGuards {
		out[i].Rule = r
		at[r] = i
		sessions[i] = map[string]bool{}
		denied[i], softened[i] = map[string]int{}, map[string]int{}
	}
	for _, r := range recs {
		i, ok := at[r.Rule]
		if r.Kind != "guard" || !ok {
			continue
		}
		g := &out[i]
		switch r.Action {
		case "deny":
			g.Denials++
			g.Fired = true
			denied[i][r.Session]++
		case "note":
			g.Notes++
			g.Fired = true
		case "softened":
			g.Softenings++
			softened[i][r.Session]++
		default:
			continue
		}
		g.Recorded = true
		if r.Session != "" {
			sessions[i][r.Session] = true
		}
	}
	for i := range out {
		out[i].Sessions = len(sessions[i])
		for s, n := range softened[i] {
			out[i].Unlogged += max(0, n-denied[i][s]/softenAfter)
		}
	}
	return out
}

// writeGuards prints the guard counts; "no data" marks a figure with no
// record behind it.
func writeGuards(w io.Writer, guards []GuardCount) {
	if len(guards) == 0 {
		return
	}
	fig := func(known bool, n int) string {
		if !known {
			return "no data"
		}
		return strconv.Itoa(n)
	}
	_, _ = fmt.Fprintln(w, "\nGUARD COUNTS")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "RULE\tDENIALS\tNOTES\tSOFTENINGS\tSESSIONS")
	for _, g := range guards {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", g.Rule, fig(g.Fired, g.Denials), fig(g.Fired, g.Notes),
			fig(g.Recorded, g.Softenings), fig(g.Recorded, g.Sessions))
	}
	_ = tw.Flush()
	for _, g := range guards {
		if g.Fired && g.Unlogged > 0 {
			_, _ = fmt.Fprintf(w, "%s: %d of %d softenings predate the logging of denials and notes: its denials and notes are a lower bound for these days\n",
				g.Rule, g.Unlogged, g.Softenings)
		}
	}
}
