package outcomes

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// PR is what gh pr view reports about a pull request.
type PR struct {
	Additions, Deletions, Files int
	Merged                      bool
}

// Lines is the lines the pull request changed.
func (p PR) Lines() int { return p.Additions + p.Deletions }

// Input is everything Build reads. The three lookups are functions so the
// report can be tested without Claude Code's files or gh.
type Input struct {
	// Records are the decision log records of the window.
	Records []route.Record
	// Earlier are the records before the window: they only tell a copy of a
	// worker Record in it from a new pick.
	Earlier []route.Record
	// Since is the start of the reported period, zero for all of the log.
	Since time.Time
	// Worker returns the transcript of the session a worker Record launched.
	Worker func(r route.Record) (Transcript, bool)
	// Session returns the transcript of a Claude session id.
	Session func(id string) (Transcript, bool)
	// PR looks a pull request up by URL.
	PR func(url string) (PR, bool)
	// Baseline holds the medians the flags compare with; nil means no flags.
	Baseline *Baseline
}

// Baseline holds medians per Type. Rounds and Findings come from decision
// records; Cost, Context and Compactions from transcripts.
type Baseline struct {
	Workers     int
	Cost        map[string]float64
	Context     map[string]float64
	Compactions map[string]float64
	Rounds      map[string]float64
	Findings    map[string]float64
	// RoundsAll and FindingsAll are the overall medians, used when a Type has
	// no median of its own; HasRounds and HasFindings say whether there is data.
	RoundsAll, FindingsAll float64
	HasRounds, HasFindings bool
	Total                  float64
	UnknownModels          int
}

// Worker is one worker decision with its outcome.
type Worker struct {
	Name, Type, Row string
	Tier            route.Tier
	Cost            float64
	PeakContext     int
	Compactions     int
	PRs             int
	Lines           int
	Files           int
	MergedLines     int
	Rounds          int
	Findings        int // P1 + P2
	// FindingsUnknown: no review of this worker had its findings read (there
	// was none, or only ones whose findings qm never reads), so Findings is
	// unknown, not 0, and is left out of the P1+P2 medians and comparisons.
	FindingsUnknown bool
	Flag            string
	// Resolved: the transcript was found. Measured: and it has usage, so a
	// peak context. Priced: and the cost read from it is one (not all of
	// unpriced models). Described counts the PRs gh could describe.
	Resolved, Measured, Priced bool
	Described                  int
}

// Coordinator is a session the log names as one (Coordinators) that replied in
// the reported period and is not measured as a worker.
type Coordinator struct {
	Session     string
	Cost        float64
	Compactions int
	PeakContext int
	// Measured and Priced as in Worker.
	Measured, Priced bool
}

// Row is one tier of the by-tier table.
type Row struct {
	Tier        route.Tier
	Workers     int
	Cost        float64
	MergedLines int
	Compactions int
	// Resolved and Priced count the workers with a transcript and with a
	// cost; PRs and Described the pull requests found and described. With
	// none, the figure is unknown, not 0.
	Resolved, Priced, PRs, Described int
}

// CostPerLine is dollars per merged line, 0 when nothing merged.
func (r Row) CostPerLine() float64 {
	if r.MergedLines == 0 {
		return 0
	}
	return r.Cost / float64(r.MergedLines)
}

// Report is the built report.
type Report struct {
	Workers      []Worker
	Tiers        []Row
	Coordinators []Coordinator
	// NoSpawner counts the workers whose Records name no spawning session.
	NoSpawner int
	// ReviewsLinked and ReviewsUnlinked count the review Records of the
	// period that are, and are not, counted for one of Workers.
	ReviewsLinked, ReviewsUnlinked int
	Softened                       []route.Record
	// Guards count each softening guard's denials, notes and softenings.
	Guards []GuardCount
	// Problems are the problems sessions and reviewers recorded, the same
	// one grouped.
	Problems  []ProblemCount
	Overrides Overrides
	Flags     []string
	Total     float64
	// Notes say what the report could not compare or resolve.
	Notes []string
	// UnresolvedWorkers are workers with a session whose transcript is missing; UnresolvedPRs
	// are pull requests gh could not describe; UnknownModels counts messages
	// of a model with no price. Their cost or lines are missing from the totals.
	UnresolvedWorkers, UnresolvedPRs, UnknownModels int
}

// reviewStats is the review rounds and P1+P2 findings of a worker decision;
// linked counts its review Records, read those whose findings were read.
type reviewStats struct{ rounds, findings, read, linked int }

// unreadVerdicts mark a review whose findings qm never reads: "agent", a
// review started through the Agent tool and logged by the reviewer-model hook,
// and "session", a reviewer session started by qm spawn worker --type review.
// Each counts as a round.
var unreadVerdicts = map[string]bool{"agent": true, sessionVerdict: true}

// sessionVerdict marks the review Record of a reviewer session.
const sessionVerdict = "session"

// detail is a review Record's Detail.
type detail struct {
	Verdict string
	P1, P2  int
}

// reviewDetail reads r's Detail; false when it is not the review JSON.
func reviewDetail(r route.Record) (detail, bool) {
	var d detail
	err := json.Unmarshal([]byte(r.Detail), &d)
	return d, err == nil
}

// reviewerType is the worker Type of a reviewer session; such a worker is
// not the target of the reviews on its branch.
const reviewerType = "review"

type branchKey struct{ project, branch string }

// A workerRoot says which worker a worker Record belongs to: index is the
// Record that counts as the worker (the first in recs of its sessions), -1 for
// a worker first decided before recs (in Earlier, so before --since). again
// says that the Record restates a session already logged (a resume), whose
// transcript is measured once already.
type workerRoot struct {
	index int
	again bool
}

// workerRoots reads which worker each worker Record of recs is. qm up logs a
// worker it restores or replaces in a fresh session as a Record that copies
// the decision and names the session it took over from (Replaces); a resume
// restates the profile under the same session id. Neither is a worker of its
// own. A copy whose original is logged nowhere stands for that worker, and
// so does the first of its copies for the next.
//
// The log is in file order, not time order: qm up's recovery can append a
// worker's own Record after the copy that replaced it. So the session ids of
// actual Records (again only for those) are kept apart from the ids named only
// by Replaces, which tie a lineage together. An id maps to the first root it
// was seen with, so a chain is read in one pass and a cycle cannot loop.
func workerRoots(earlier, recs []route.Record) map[int]workerRoot {
	logged := map[string]int{} // session id of an actual Record -> root index
	named := map[string]int{}  // session id named only by Replaces -> root index
	for _, r := range earlier {
		if r.Kind != "worker" {
			continue
		}
		if r.ClaudeSession != "" {
			logged[r.ClaudeSession] = -1
		}
		if r.Replaces != "" {
			named[r.Replaces] = -1
		}
	}
	lookup := func(id string) (int, bool) {
		if id == "" {
			return 0, false
		}
		if j, ok := logged[id]; ok {
			return j, true
		}
		j, ok := named[id]
		return j, ok
	}
	roots := map[int]workerRoot{}
	for i, r := range recs {
		if r.Kind != "worker" {
			continue
		}
		root := workerRoot{index: i}
		if j, ok := logged[r.ClaudeSession]; ok && r.ClaudeSession != "" {
			root = workerRoot{index: j, again: true}
		} else if j, ok := lookup(r.ClaudeSession); ok {
			root.index = j // a predecessor logged after its replacement
		} else if j, ok := lookup(r.Replaces); ok {
			root.index = j
		}
		if _, ok := logged[r.ClaudeSession]; r.ClaudeSession != "" && !ok {
			logged[r.ClaudeSession] = root.index
		}
		if _, ok := lookup(r.Replaces); !ok && r.Replaces != "" {
			named[r.Replaces] = root.index
		}
		roots[i] = root
	}
	return roots
}

// ownsBranch says whether worker Record i of recs can take the reviews on its
// branch: not a resume's restatement (the branch may be another worker's by
// then), and the worker's first Record or a later session that started
// (qm up can log a start that never ran). started nil counts every one.
func ownsBranch(recs []route.Record, i int, roots map[int]workerRoot, started func(route.Record) bool) bool {
	root := roots[i]
	if root.again {
		return false
	}
	return root.index == i || started == nil || started(recs[i])
}

// reviewStart is when the review of r began: the start qm spawn review
// recorded; for a Record without one, the time its run id starts with (the
// Record is logged when the review ends), else the Record's.
func reviewStart(r route.Record) time.Time {
	if !r.Started.IsZero() {
		return r.Started
	}
	const layout = "20060102-150405"
	if len(r.Name) > len(layout) {
		if t, err := time.Parse(layout, r.Name[:len(layout)]); err == nil {
			return t
		}
	}
	return r.Time
}

// past stands for a worker of an earlier period: it has no row in the report.
const past = -1

// latestBefore is the Record of list, indexes in recs, latest written by start.
func latestBefore(recs []route.Record, list []int, start time.Time) (int, bool) {
	best := -1
	for _, j := range list {
		if !recs[j].Time.After(start) && (best < 0 || !recs[j].Time.Before(recs[best].Time)) {
			best = j
		}
	}
	return best, best >= 0
}

// assignReviews gives each review Record to one worker, by the first of these
// that names one:
//
//  1. the session on the Record is a worker's: that worker ran it;
//  2. the latest worker on the review's project and branch when it began, so a
//     branch reused by two workers does not mix their reviews. A review with no
//     branch, or of a range that ends off it, matches none.
//
// A review of a worker of an earlier period (one of earlier, or of roots
// before recs) is that worker's and nobody else's. The result is keyed by the
// index in recs of the worker's Record (its root); started as in ownsBranch.
//
// The pull request on a review Record names no owner: what a transcript says
// of who opened it is not exact evidence.
func assignReviews(earlier, recs []route.Record, roots map[int]workerRoot, started func(route.Record) bool) map[int]reviewStats {
	sessions := map[string]int{} // a worker's session, a reviewer's too -> its root
	for _, r := range earlier {
		if r.Kind == "worker" {
			sessions[r.ClaudeSession] = past
		}
	}
	workers := map[branchKey][]int{}
	for i, r := range recs {
		if r.Kind != "worker" {
			continue
		}
		sessions[r.ClaudeSession] = roots[i].index
		if r.Type == reviewerType {
			continue // it takes no review it did not run
		}
		if ownsBranch(recs, i, roots, started) {
			k := branchKey{r.Project, r.Branch}
			workers[k] = append(workers[k], i)
		}
	}
	delete(sessions, "") // a Record with no session names no worker
	out := map[int]reviewStats{}
	for _, r := range recs {
		if r.Kind != "review" {
			continue
		}
		best, ok := sessions[r.Session]
		if !ok && r.Branch != "" && !r.OffBranch {
			if best, ok = latestBefore(recs, workers[branchKey{r.Project, r.Branch}], reviewStart(r)); ok {
				best = roots[best].index
			}
		}
		if !ok || best == past {
			continue
		}
		s := out[best]
		s.linked++
		if r.Round > s.rounds {
			s.rounds = r.Round
		}
		// A Detail that is not the review JSON says nothing of the
		// findings: unread, like an Agent review.
		if d, ok := reviewDetail(r); ok && !unreadVerdicts[d.Verdict] {
			s.findings += d.P1 + d.P2
			s.read++
		}
		out[best] = s
	}
	return out
}

var modelRank = map[string]int{"haiku": 0, "sonnet": 1, "opus": 2, "fable": 3}
var effortRank = map[string]int{"low": 0, "medium": 1, "high": 2, "xhigh": 3, "max": 4}

// belowOpusHigh reports whether t is a downgrade from opus/high. A tier with a
// model or effort this code does not know is not called a downgrade.
func belowOpusHigh(t route.Tier) bool {
	m, ok := modelRank[t.Model]
	e, ok2 := effortRank[t.Effort]
	if !ok || !ok2 {
		return false
	}
	if m != modelRank["opus"] {
		return m < modelRank["opus"]
	}
	return e < effortRank["high"]
}

// median returns the baseline median for a Type, else the overall median.
func median(byType map[string]float64, all float64, hasAll bool, ty string) (med float64, scope string, ok bool) {
	if v, found := byType[ty]; found {
		return v, "type " + ty, true
	}
	if hasAll {
		return all, "overall", true
	}
	return 0, "", false
}

// oncePerPR asks look about each pull request once, however its address is
// written.
func oncePerPR(look func(url string) (PR, bool)) func(string) (PR, bool) {
	type answer struct {
		pr PR
		ok bool
	}
	seen := map[string]answer{}
	return func(u string) (PR, bool) {
		k := cmp.Or(route.CanonicalPR(u), u)
		a, done := seen[k]
		if !done {
			a.pr, a.ok = look(u)
			seen[k] = a
		}
		return a.pr, a.ok
	}
}

// addSession adds the transcript of worker Record r, one session of w, to w:
// its cost, compactions and pull requests add up, the peak context is the
// highest, and w is measured and priced only if every session found is. A
// worker's first session with no transcript leaves it unresolved; a later one
// (qm up may log a session whose launch never ran) leaves w as it was, and
// addSession says false so that the report notes it.
func (rep *Report) addSession(w *Worker, in Input, t Transcript, ok, first bool) bool {
	if !ok {
		if first {
			rep.UnresolvedWorkers++
			w.Resolved, w.Measured, w.Priced = false, false, false
		}
		return false
	}
	w.Cost += t.Cost
	w.Compactions += t.Compactions
	w.PeakContext = max(w.PeakContext, t.PeakContext)
	w.Measured = w.Measured && !t.Unmeasured
	w.Priced = w.Priced && priced(t)
	rep.UnknownModels += t.UnknownModels
	for _, u := range t.PRURLs {
		w.PRs++
		pr, ok := in.PR(u)
		if !ok {
			rep.UnresolvedPRs++
			continue
		}
		w.Described++
		w.Lines += pr.Lines()
		w.Files += pr.Files
		if pr.Merged {
			w.MergedLines += pr.Lines()
		}
	}
	return true
}

// Build joins the records, transcripts and pull requests into a report.
func Build(in Input) Report {
	roots := workerRoots(in.Earlier, in.Records)
	// Each worker transcript is looked up once: it measures the worker and
	// tells whether a later session ever started.
	type found struct {
		t  Transcript
		ok bool
	}
	seen := map[[2]string]found{}
	transcript := func(r route.Record) (Transcript, bool) {
		k := [2]string{r.ClaudeSession, r.Name}
		f, done := seen[k]
		if !done {
			f.t, f.ok = in.Worker(r)
			seen[k] = f
		}
		return f.t, f.ok
	}
	// Only the transcript of the session the Record names says that the session
	// ran: one found by name may be another's, and is only measured.
	started := func(r route.Record) bool {
		t, ok := transcript(r)
		return ok && t.Session == r.ClaudeSession
	}
	in.PR = oncePerPR(in.PR)
	reviews := assignReviews(in.Earlier, in.Records, roots, started)
	rep := Report{Overrides: countOverrides(in.Records, roots), Guards: countGuards(in.Records), Problems: countProblems(in.Records)}
	at := map[int]int{}          // a root's index in recs -> its place in rep.Workers
	unstarted := 0               // later sessions of workers with no transcript
	charged := map[string]bool{} // the sessions measured as workers
	noted := map[string]bool{}
	note := func(s string) {
		if !noted[s] {
			noted[s] = true
			rep.Notes = append(rep.Notes, s)
		}
	}
	for i, r := range in.Records {
		if r.Kind == "guard" && r.Action == "softened" {
			rep.Softened = append(rep.Softened, r)
		}
		if r.Kind != "worker" || r.Decision == nil {
			continue
		}
		if root := roots[i]; root.index != i {
			// A later session of a worker: its own transcript adds to the
			// worker's, unless it is one measured already or the worker is
			// of an earlier period.
			if k, ok := at[root.index]; ok && !root.again {
				t, ok := transcript(r)
				charged[t.Session] = true
				if !rep.addSession(&rep.Workers[k], in, t, ok, false) {
					unstarted++
				}
			}
			continue
		}
		w := Worker{Name: r.Name, Type: r.Type, Row: r.Decision.Row, Tier: r.Decision.Tier,
			Resolved: true, Measured: true, Priced: true}
		t, ok := transcript(r)
		charged[t.Session] = true
		rep.addSession(&w, in, t, ok, true)
		rs := reviews[i]
		w.Rounds, w.Findings, w.FindingsUnknown = rs.rounds, rs.findings, rs.read == 0
		if b := in.Baseline; b != nil && belowOpusHigh(w.Tier) && w.Type != reviewerType {
			label := w.Row
			if label == "" {
				label = w.Name
			}
			ty := w.Type
			if med, scope, ok := median(b.Rounds, b.RoundsAll, b.HasRounds, ty); !ok {
				note(fmt.Sprintf("no baseline for type %q: review rounds are not compared", ty))
			} else if float64(w.Rounds) > med {
				w.Flag = fmt.Sprintf("flag: %s (review rounds %d, baseline median %.1f, %s)", label, w.Rounds, med, scope)
			}
			if w.Flag == "" && !w.FindingsUnknown {
				if med, scope, ok := median(b.Findings, b.FindingsAll, b.HasFindings, ty); !ok {
					note(fmt.Sprintf("no baseline for type %q: P1+P2 findings are not compared (they need decision records from before --before)", ty))
				} else if float64(w.Findings) > med {
					w.Flag = fmt.Sprintf("flag: %s (P1+P2 %d, baseline median %.1f, %s)", label, w.Findings, med, scope)
				}
			}
		}
		if w.Flag != "" {
			rep.Flags = append(rep.Flags, w.Flag)
		}
		at[i] = len(rep.Workers)
		rep.Workers = append(rep.Workers, w)
	}
	spawned := map[int]bool{} // workers with a recorded spawner, by root
	for i, r := range in.Records {
		if r.Kind == "worker" && r.Session != "" {
			spawned[roots[i].index] = true
		}
	}
	for root := range at {
		if !spawned[root] {
			rep.NoSpawner++
		}
		rep.ReviewsLinked += reviews[root].linked
	}
	rep.ReviewsUnlinked = -rep.ReviewsLinked
	for _, r := range in.Records {
		if r.Kind == "review" {
			rep.ReviewsUnlinked++
		}
	}
	for _, w := range rep.Workers {
		rep.Total += w.Cost
	}
	if unstarted > 0 {
		note(fmt.Sprintf("%d later session(s) qm up started for a worker have no transcript (never run, or removed): "+
			"their cost is not in the totals", unstarted))
	}
	byTier := map[route.Tier]*Row{}
	for _, w := range rep.Workers {
		row := byTier[w.Tier]
		if row == nil {
			row = &Row{Tier: w.Tier}
			byTier[w.Tier] = row
		}
		row.Workers++
		row.Cost += w.Cost
		row.MergedLines += w.MergedLines
		row.Compactions += w.Compactions
		row.PRs += w.PRs
		row.Described += w.Described
		if w.Resolved {
			row.Resolved++
		}
		if w.Priced {
			row.Priced++
		}
	}
	for _, r := range byTier {
		rep.Tiers = append(rep.Tiers, *r)
	}
	sort.Slice(rep.Tiers, func(i, j int) bool {
		a, b := rep.Tiers[i].Tier, rep.Tiers[j].Tier
		// The strings last: a name this code does not know ranks as 0.
		return cmp.Or(cmp.Compare(modelRank[a.Model], modelRank[b.Model]), cmp.Compare(a.Model, b.Model),
			cmp.Compare(effortRank[a.Effort], effortRank[b.Effort]), cmp.Compare(a.Effort, b.Effort)) < 0
	})
	for _, id := range Coordinators(slices.Concat(in.Earlier, in.Records)) {
		if charged[id] {
			continue
		}
		if t, ok := in.Session(id); ok && !t.LastReply.IsZero() && !t.LastReply.Before(in.Since) {
			rep.Coordinators = append(rep.Coordinators, Coordinator{Session: id, Cost: t.Cost, Compactions: t.Compactions,
				PeakContext: t.PeakContext, Measured: !t.Unmeasured, Priced: priced(t)})
			rep.UnknownModels += t.UnknownModels
		}
	}
	if b := in.Baseline; b != nil {
		switch {
		case len(b.types()) == 0:
			note("the baseline has no sessions, so nothing is compared with it")
		case b.untypedOnly():
			note("the baseline sessions have no task type, so the two sides cannot be compared row by row; flags use the overall medians")
		}
	}
	return rep
}

// priced says whether t's cost is a figure: not the 0 of a session with no
// usage, or whose messages are all of unpriced models.
func priced(t Transcript) bool { return !t.Unmeasured && (t.Cost != 0 || t.UnknownModels == 0) }

// types are the task types the baseline says anything about, from its
// sessions (every one has a compaction count) or the decision log's P1+P2.
func (b *Baseline) types() []string {
	types := slices.Concat(slices.Collect(maps.Keys(b.Compactions)), slices.Collect(maps.Keys(b.Findings)))
	slices.Sort(types)
	return slices.Compact(types)
}

// untypedOnly: the baseline has figures and none is for a task type.
func (b *Baseline) untypedOnly() bool { return slices.Equal(b.types(), []string{untyped}) }

// Median is the median of vals, 0 for none.
func Median(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	v := append([]float64(nil), vals...)
	sort.Float64s(v)
	n := len(v)
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

// BaselineInput is what ComputeBaseline reads.
type BaselineInput struct {
	// Records are all decision records; those before Before supply the P1+P2
	// medians per Type.
	Records []route.Record
	Before  time.Time
	// Sessions are the worker transcripts started before Before.
	Sessions []BaselineSession
	// Started says whether a worker Record's session has a transcript, so a
	// start qm up logged that never ran takes no reviews; nil counts all.
	Started func(route.Record) bool
	// Selected says whether a worker Record is of the projects asked for, whose
	// P1+P2 alone are taken; nil takes all.
	Selected func(route.Record) bool
}

// BaselineSession is one worker transcript. Type comes from a decision record
// or the brief, "" when neither names one. Rounds is the number of review
// sessions on the worker's branch, -1 for a reviewer or a worker with no
// feature branch (it has no rounds).
type BaselineSession struct {
	Type   string
	Rounds int
	Transcript
}

// untyped is the Type of a transcript no record or brief gives a type.
const untyped = "untyped"

func medians(m map[string][]float64) map[string]float64 {
	out := map[string]float64{}
	for k, v := range m {
		out[k] = Median(v)
	}
	return out
}

// ComputeBaseline takes medians per Type. Transcripts give cost, peak context,
// compactions and review rounds (reviewer sessions on the branch); P1+P2
// findings cannot be read reliably from a transcript, so they come only from
// decision records before Before.
func ComputeBaseline(in BaselineInput) *Baseline {
	cost, ctx, comp, rounds := map[string][]float64{}, map[string][]float64{}, map[string][]float64{}, map[string][]float64{}
	var allRounds []float64
	b := &Baseline{}
	for _, s := range in.Sessions {
		ty := s.Type
		if ty == "" {
			ty = untyped
		}
		// A session with no figure is no sample of 0.
		if priced(s.Transcript) {
			cost[ty] = append(cost[ty], s.Cost)
			b.Total += s.Cost
		}
		if !s.Unmeasured {
			ctx[ty] = append(ctx[ty], float64(s.PeakContext))
		}
		comp[ty] = append(comp[ty], float64(s.Compactions))
		if s.Rounds >= 0 {
			rounds[ty] = append(rounds[ty], float64(s.Rounds))
			allRounds = append(allRounds, float64(s.Rounds))
		}
		b.Workers++
		b.UnknownModels += s.UnknownModels
	}
	b.Cost, b.Context, b.Compactions, b.Rounds = medians(cost), medians(ctx), medians(comp), medians(rounds)
	b.RoundsAll, b.HasRounds = Median(allRounds), len(allRounds) > 0
	var before []route.Record
	for _, r := range in.Records {
		if r.Time.Before(in.Before) {
			before = append(before, r)
		}
	}
	rv := assignReviews(nil, before, workerRoots(nil, before), in.Started) // a restored worker once
	finds := map[string][]float64{}
	var allFinds []float64
	for i, r := range before {
		if r.Kind != "worker" || r.Type == reviewerType || rv[i].read == 0 || in.Selected != nil && !in.Selected(r) {
			continue
		}
		ty := r.Type
		if ty == "" {
			ty = untyped
		}
		finds[ty] = append(finds[ty], float64(rv[i].findings))
		allFinds = append(allFinds, float64(rv[i].findings))
	}
	b.Findings = medians(finds)
	b.FindingsAll, b.HasFindings = Median(allFinds), len(allFinds) > 0
	return b
}

// noData stands in a table for a figure with nothing behind it.
const noData = "n/a"

// figure is s, or noData when nothing is behind it.
func figure(known bool, s string) string {
	if !known {
		return noData
	}
	return s
}

func dollars(known bool, v float64) string { return figure(known, fmt.Sprintf("$%.2f", v)) }

func count(known bool, n int) string { return figure(known, strconv.Itoa(n)) }

// Write prints the report as text.
func (rep Report) Write(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TIER\tWORKERS\tCOST\tMERGED LINES\t$/LINE\tCOMPACTIONS")
	for _, r := range rep.Tiers {
		lines := r.Resolved > 0 && (r.PRs == 0 || r.Described > 0)
		_, _ = fmt.Fprintf(tw, "%s/%s\t%d\t%s\t%s\t%s\t%s\n", r.Tier.Model, r.Tier.Effort, r.Workers, dollars(r.Priced > 0, r.Cost),
			count(lines, r.MergedLines), figure(r.Priced > 0 && r.MergedLines > 0, fmt.Sprintf("$%.3f", r.CostPerLine())), count(r.Resolved > 0, r.Compactions))
	}
	_ = tw.Flush()
	priced := slices.ContainsFunc(rep.Workers, func(x Worker) bool { return x.Priced })
	total := "no data"
	if priced {
		total = dollars(true, rep.Total)
	}
	_, _ = fmt.Fprintf(w, "\nworkers: %d, API-equivalent cost %s\n", len(rep.Workers), total)
	if len(rep.Workers) > 0 {
		_, _ = fmt.Fprintln(w, "\nWORKERS")
		tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "NAME\tTYPE\tTIER\tCOST\tPEAK CONTEXT\tCOMPACTIONS\tPRS\tFILES\tLINES\tROUNDS\tP1+P2")
		for _, x := range rep.Workers {
			lines := x.Resolved && (x.PRs == 0 || x.Described > 0)
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s/%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", plain.Line(x.Name), plain.Line(x.Type), x.Tier.Model, x.Tier.Effort,
				dollars(x.Priced, x.Cost), count(x.Measured, x.PeakContext), count(x.Resolved, x.Compactions), count(x.Resolved, x.PRs),
				count(lines, x.Files), count(lines, x.Lines), x.Rounds, count(!x.FindingsUnknown, x.Findings))
		}
		_ = tw.Flush()
	}
	if rep.ReviewsLinked+rep.ReviewsUnlinked > 0 {
		_, _ = fmt.Fprintf(w, "reviews of the period: %d linked to a worker above, %d not linked\n", rep.ReviewsLinked, rep.ReviewsUnlinked)
	}
	rep.Overrides.write(w)
	if len(rep.Coordinators) > 0 {
		_, _ = fmt.Fprintln(w, "\nCOORDINATOR SESSIONS")
		tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "SESSION\tCOST\tCOMPACTIONS\tPEAK CONTEXT")
		for _, c := range rep.Coordinators {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", plain.Line(c.Session), dollars(c.Priced, c.Cost), c.Compactions, count(c.Measured, c.PeakContext))
		}
		_ = tw.Flush()
	}
	if rep.NoSpawner > 0 {
		_, _ = fmt.Fprintf(w, "%d worker(s) above have no recorded spawner: the session that spawned them is listed only if qm up names it.\n", rep.NoSpawner)
	}
	if len(rep.Softened) > 0 {
		_, _ = fmt.Fprintln(w, "\nGUARD SOFTENINGS")
		for _, r := range rep.Softened {
			_, _ = fmt.Fprintf(w, "%s  %s  %s\n", r.Time.Format(time.RFC3339), plain.Line(r.Rule), strings.TrimSpace(plain.Line(r.Detail)))
		}
	}
	writeGuards(w, rep.Guards)
	writeProblems(w, rep.Problems)
	if rep.UnresolvedWorkers+rep.UnresolvedPRs+rep.UnknownModels > 0 {
		_, _ = fmt.Fprintf(w, "\nincomplete: %d worker(s) without a transcript, %d PR(s) gh could not describe, %d message(s) of an unknown model (their cost is not counted)\n", rep.UnresolvedWorkers, rep.UnresolvedPRs, rep.UnknownModels)
	}
	for _, n := range rep.Notes {
		_, _ = fmt.Fprintln(w, "note: "+n)
	}
	if len(rep.Flags) > 0 {
		_, _ = fmt.Fprintln(w, "")
		for _, f := range rep.Flags {
			_, _ = fmt.Fprintln(w, f)
		}
	}
}

// Write prints the baseline medians per Type.
func (b *Baseline) Write(w io.Writer) {
	types := b.types()
	if len(types) == 0 {
		_, _ = fmt.Fprintln(w, "baseline: no data (no worker session before the cutoff)")
		return
	}
	total := "no data"
	if len(b.Cost) > 0 {
		total = fmt.Sprintf("$%.2f", b.Total)
	}
	_, _ = fmt.Fprintf(w, "baseline: %d worker sessions, API-equivalent cost %s\n", b.Workers, total)
	if b.UnknownModels > 0 {
		_, _ = fmt.Fprintf(w, "baseline: %d message(s) of an unknown model are not priced\n", b.UnknownModels)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TYPE\tMEDIAN COST\tMEDIAN PEAK CONTEXT\tMEDIAN COMPACTIONS\tMEDIAN ROUNDS\tMEDIAN P1+P2")
	for _, ty := range types {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", ty, medianCell(b.Cost, ty, "$%.2f"), medianCell(b.Context, ty, "%.0f"),
			medianCell(b.Compactions, ty, "%.1f"), medianCell(b.Rounds, ty, "%.1f"), medianCell(b.Findings, ty, "%.1f"))
	}
	_ = tw.Flush()
}

// medianCell is a Type's median as format writes it, or "no data".
func medianCell(byType map[string]float64, ty, format string) string {
	v, ok := byType[ty]
	if !ok {
		return "no data"
	}
	return fmt.Sprintf(format, v)
}
