package outcomes

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"text/tabwriter"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// OverrideRow is one table row's picks: how many the table gave that row, and
// how many of them were overridden, by --force or by the coordinator's hint,
// to a stronger or a weaker tier. Target is the tier they went to most often,
// TargetCount how many did.
type OverrideRow struct {
	Kind, Row               string
	Picks, Stronger, Weaker int
	Target                  string
	TargetCount             int
}

// Overrides is the report's picture of the picks that did not take the
// table's.
type Overrides struct {
	Rows []OverrideRow
	// Recorded counts the Records that keep the table's pick; Unrecorded the
	// forced or hint-decided ones that do not (or whose direction cannot be
	// told), which are in no row.
	Recorded, Unrecorded int
}

// isPick says whether r is the Record of one routing pick: a worker's or a
// review's. A reviewer session logs both; its worker Record counts.
func isPick(r route.Record) bool {
	if r.Decision == nil {
		return false
	}
	if r.Kind == "worker" {
		return true
	}
	d, ok := reviewDetail(r)
	return r.Kind == "review" && (!ok || d.Verdict != sessionVerdict)
}

// overridable are the rows of a decision that did not take the table's pick,
// or may not have: one with no table pick is from before it was kept.
var overridable = []string{"force", "local", "local-error"}

// countOverrides reads the picks of recs, given each worker Record's root
// (workerRoots): a worker Record that copies another's decision is no pick.
func countOverrides(recs []route.Record, roots map[int]workerRoot) Overrides {
	var o Overrides
	rows := map[[2]string]*OverrideRow{}
	targets := map[[2]string]map[string]int{}
	for i, r := range recs {
		if !isPick(r) {
			continue
		}
		if root, ok := roots[i]; ok && root.index != i {
			continue
		}
		d := r.Decision
		row, direction, target := d.Row, 0, ""
		if t := d.Table; t != nil {
			var ok bool
			if direction, target, ok = compare(*d, *t); !ok {
				o.Unrecorded++
				continue
			}
			row = t.Row
			o.Recorded++
		} else if slices.Contains(overridable, d.Row) || route.HintOnly(*d, r.Size) {
			o.Unrecorded++
			continue
		}
		if row == "" {
			continue
		}
		k := [2]string{d.Kind, row}
		x := rows[k]
		if x == nil {
			x = &OverrideRow{Kind: d.Kind, Row: row}
			rows[k], targets[k] = x, map[string]int{}
		}
		x.Picks++
		switch {
		case direction > 0:
			x.Stronger++
		case direction < 0:
			x.Weaker++
		default:
			continue
		}
		targets[k][target]++
	}
	for k, x := range rows {
		for target, n := range targets[k] {
			if n > x.TargetCount || n == x.TargetCount && target < x.Target {
				x.Target, x.TargetCount = target, n
			}
		}
		o.Rows = append(o.Rows, *x)
	}
	// Worker rows first.
	sort.Slice(o.Rows, func(i, j int) bool {
		a, b := o.Rows[i], o.Rows[j]
		if a.Kind != b.Kind {
			return a.Kind > b.Kind
		}
		return a.Row < b.Row
	})
	return o
}

// compare says where d went from the table's pick t: 1 stronger, -1 weaker, 0
// the same, and the tier it went to. A stronger model is stronger whatever the
// effort. A review that kept its Codex tier ran on Codex and is judged by that
// tier alone; one with none ran on Claude. ok is false for a model or effort
// this qm does not know, and for a Codex tier the table's pick has none to
// compare with.
func compare(d route.Decision, t route.TablePick) (direction int, target string, ok bool) {
	if d.Codex != nil {
		if t.Codex == nil {
			return 0, "", false
		}
		to, ok1 := codexRank(*d.Codex)
		from, ok2 := codexRank(*t.Codex)
		return sign(to - from), "codex " + d.Codex.Model + "/" + d.Codex.Effort, ok1 && ok2
	}
	to, ok1 := tierRank(d.Tier)
	from, ok2 := tierRank(t.Tier)
	return sign(to - from), d.Tier.Model + "/" + d.Tier.Effort, ok1 && ok2
}

func tierRank(t route.Tier) (int, bool) {
	m, ok1 := modelRank[t.Model]
	e, ok2 := effortRank[t.Effort]
	return m*len(effortRank) + e, ok1 && ok2
}

// codexRank orders the Codex tiers by policy's lists, weakest first.
func codexRank(t route.CodexTier) (int, bool) {
	m := slices.Index(policy.CodexModels, t.Model)
	e := slices.Index(policy.CodexEfforts, t.Effort)
	return m*len(policy.CodexEfforts) + e, m >= 0 && e >= 0
}

func sign(n int) int {
	return max(-1, min(1, n))
}

// write prints the section; nothing when there was no pick.
func (o Overrides) write(w io.Writer) {
	if len(o.Rows) == 0 && o.Unrecorded == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "\nOVERRIDES")
	if len(o.Rows) == 0 {
		_, _ = fmt.Fprintf(w, "no data: not recorded for %d forced or hint-decided pick(s)\n", o.Unrecorded)
		return
	}
	// With only older Records of the overrides, how many a row had is unknown,
	// not 0.
	known := o.Recorded > 0 || o.Unrecorded == 0
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KIND\tTABLE ROW\tPICKS\tOVERRIDDEN\tSTRONGER\tWEAKER\tMOST OFTEN TO")
	for _, x := range o.Rows {
		target := figure(known, "-")
		if x.TargetCount > 0 {
			target = fmt.Sprintf("%s (%d)", plain.Line(x.Target), x.TargetCount)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", plain.Line(x.Kind), plain.Line(x.Row), x.Picks, count(known, x.Stronger+x.Weaker), count(known, x.Stronger), count(known, x.Weaker), target)
	}
	_ = tw.Flush()
	if o.Unrecorded > 0 {
		_, _ = fmt.Fprintf(w, "not recorded: %d forced or hint-decided pick(s) with no table pick; they are in no row, so the counts can be too low\n", o.Unrecorded)
	}
}
