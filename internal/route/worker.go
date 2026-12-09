package route

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/IZZY-Agency/quartermaster/internal/limits"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
	"github.com/IZZY-Agency/quartermaster/internal/typesafe"
)

// WorkerInput is what the coordinator gives route for one worker. Type is one
// of feature, fix, fix-pass, docs, release-paperwork, research, migration, ui,
// review; Size is S, M or L. Hint is the coordinator's own pick; Force, with
// ForceWhy, overrides the table.
type WorkerInput struct {
	Brief    string
	Type     string
	Size     string
	Repo     string
	Hint     *Tier
	Force    *Tier
	ForceWhy string
}

// WorkerJudgments are Jev's answers about a worker brief, and whether they
// could be had at all. Local: the privacy gate kept the brief on this
// machine. Failed: the gate or Jev failed. Either sends the table to the
// coordinator's hint.
type WorkerJudgments struct {
	Role       string
	Mechanical float64
	Security   float64
	LiveData   float64
	RootCause  float64
	DesignOpen float64
	Visual     float64
	Local      bool
	Failed     bool
}

// Reasons route gives when it cannot or does not ask Jev.
const (
	ReasonJevOff    = "Jev off (no TypeSafe key)"
	ReasonDownshift = "Claude 5-hour usage above 90%"
)

var (
	validModels  = []string{"sonnet", "opus", "fable", "haiku"}
	validEfforts = []string{"low", "medium", "high", "xhigh", "max"}
)

// DecideWorker picks the tier for a worker. ask nil means Jev is off: the gate
// is not called and nothing leaves the machine. A failing gate or Jev falls
// back to the hint (row local-error); only bad input is an error. A forced
// pick is the forced tier whatever happens; the brief is still judged, for the
// record (Decision.Table). Every judgment has judgeLimit; past it the table
// picks as with Jev off.
func DecideWorker(ctx context.Context, in WorkerInput, ask Asker, gate Gater, claude limits.ClaudeState) (Decision, error) {
	if err := checkWorkerInput(in); err != nil {
		return Decision{}, err
	}
	if in.Force == nil {
		d, _, err := decideByTable(ctx, in, ask, gate, claude)
		return d, err
	}
	d := Decision{Kind: "worker", Tier: *in.Force, Row: "force",
		Reasons: []string{"forced by the coordinator: " + in.ForceWhy}}
	unforced := in
	unforced.Force, unforced.ForceWhy = nil, ""
	t, unjudged, err := decideByTable(ctx, unforced, ask, gate, claude)
	if err != nil {
		d.Reasons = append(d.Reasons, "the table's pick was not judged: "+err.Error())
		return d, nil
	}
	// Of t's reasons none is taken: the forced pick has its own.
	d.Local, d.JevOff, d.Judgments, d.Errors = t.Local, t.JevOff, t.Judgments, t.Errors
	// The pick of the table alone: t's own, or, where the coordinator's hint
	// had a part in it, the one without the hint.
	d.Table = t.Table
	if d.Table == nil {
		d.Table = &TablePick{Row: t.Row, Tier: t.Tier}
	}
	if unjudged != "" {
		d.Reasons = append(d.Reasons, "the table's pick was not judged: "+unjudged)
	}
	return d, nil
}

// decideByTable is DecideWorker for an input with no forced tier. unjudged is
// the fixed word for why Jev judged nothing, "" when it did.
func decideByTable(ctx context.Context, in WorkerInput, ask Asker, gate Gater, claude limits.ClaudeState) (d Decision, unjudged string, err error) {
	d = Decision{Kind: "worker"}
	var j WorkerJudgments
	switch {
	case ask == nil:
		j = WorkerJudgmentsWithoutJev(in)
		d.JevOff = true
		d.Reasons = append(d.Reasons, ReasonJevOff)
		unjudged = ReasonJevOff
	case gate == nil:
		return Decision{}, "", errors.New("route: Jev is on but there is no privacy gate")
	default:
		judge, gate, late, cancel := judgment(ctx, gate)
		defer cancel()
		var why string
		res, err := gate.Gate(judge, in.Brief)
		switch {
		case err != nil:
			j.Failed, unjudged, why = true, reasonGateFailed, reasonGateFailed
			d.Errors = append(d.Errors, "privacy gate: "+err.Error())
		case res.Local:
			j.Local, unjudged = true, reasonKeptLocal
			why = "privacy gate kept the brief local: " + res.Reason
		default:
			j, err = askWorker(judge, ask, res.Text)
			if err != nil {
				j, unjudged, why = WorkerJudgments{Failed: true}, reasonJevFailed, reasonJevFailed
				d.Errors = append(d.Errors, "Jev: "+err.Error())
			}
		}
		// Past the limit any answer is dropped, even one that came back whole.
		if late() {
			j, unjudged, why = WorkerJudgmentsWithoutJev(in), reasonLate, reasonLate
			d.JevOff = true
		}
		d.Local = j.Local
		if why != "" {
			d.Reasons = append(d.Reasons, why)
		}
	}

	var down bool
	d.Tier, d.Row, down = tablePick(j, in, claude)
	d.Reasons = append(d.Reasons, rowReason(d.Row, in))
	if !d.JevOff && !j.Local && !j.Failed {
		d.Judgments = judgmentMap(j)
	}
	if down {
		d.Reasons = append(d.Reasons, ReasonDownshift)
	}
	d.Table = withoutHint(j, d.Row, d.Tier, in, d.JevOff, claude)
	return d, unjudged, nil
}

// tablePick is the table's tier and row for j, one step down when the Claude
// usage asks for it; down says it was.
func tablePick(j WorkerJudgments, in WorkerInput, claude limits.ClaudeState) (t Tier, row string, down bool) {
	t, row = WorkerTable(j, in)
	if claude.Known && claude.FiveHourUsed > policy.DownshiftAbove && !workerRisk(j, in) &&
		!slices.Contains(policy.NoDownshiftRows, row) {
		if lower, ok := downshift(t); ok {
			return lower, row, true
		}
	}
	return t, row, false
}

// withoutHint is the table's pick without the coordinator's hint, for a
// decision the hint had a part in: a local or local-error row (kept even with
// no hint, so that such a row with no Table is always an older Record), or,
// with Jev off, a row or tier (after the downshift) the hint changed. nil for
// any other. row and tier are the pick with the hint.
func withoutHint(j WorkerJudgments, row string, tier Tier, in WorkerInput, jevOff bool, claude limits.ClaudeState) *TablePick {
	local := row == "local" || row == "local-error"
	if !local && (!jevOff || in.Hint == nil) {
		return nil
	}
	in.Hint = nil
	if !local {
		j = WorkerJudgmentsWithoutJev(in)
	}
	t, tableRow, _ := tablePick(j, in, claude)
	if !local && tableRow == row && t == tier {
		return nil
	}
	return &TablePick{Row: tableRow, Tier: t}
}

// The research row's tier for an open design up to 0.6.3, and the one the
// downshift made of it (it keeps the row). HintOnly reads Records of that time,
// so these do not follow the table or the ladder.
var (
	oldResearchOpen     = Tier{"opus", "medium"}
	oldResearchOpenDown = Tier{"sonnet", "high"}
)

// HintOnly says whether only the coordinator's hint can have decided d, a
// worker decision of that size: with Jev off nothing else leaves a design
// open. It is for a Record from before the table's pick was kept.
func HintOnly(d Decision, size string) bool {
	if d.Kind != "worker" || !d.JevOff {
		return false
	}
	switch d.Row {
	case "m-open":
		return true
	case "research":
		// A later Record with no table pick can have the old open tier only by
		// stepping down from the research row's own, and says so.
		return d.Tier == oldResearchOpenDown ||
			d.Tier == oldResearchOpen && !slices.Contains(d.Reasons, ReasonDownshift)
	case "risk-big":
		return size != "L"
	}
	return false
}

// WorkerTable is the worker decision table: the first row that matches wins.
// It returns the tier and the row's name.
func WorkerTable(j WorkerJudgments, in WorkerInput) (Tier, string) {
	if in.Force != nil {
		return *in.Force, "force"
	}
	if j.Local || j.Failed {
		row := "local"
		if j.Failed {
			row = "local-error"
		}
		if in.Hint == nil {
			return Tier(policy.WorkerTiers["local"]), row
		}
		return capTier(*in.Hint), row
	}
	risk := workerRisk(j, in)
	designOpen := j.DesignOpen >= policy.YesAt
	// Either signal makes a research worker: Jev's role, or --type research.
	research := j.Role == "research" || in.Type == "research"
	switch {
	case research:
		return Tier(policy.WorkerTiers["research"]), "research"
	case risk && (in.Size == "L" || designOpen):
		return Tier(policy.WorkerTiers["risk-big"]), "risk-big"
	case risk:
		return Tier(policy.WorkerTiers["risk"]), "risk"
	case in.Type == "ui" || j.Visual >= policy.YesAt:
		return Tier(policy.WorkerTiers["ui"]), "ui"
	case in.Size == "S" && (in.Type == "docs" || in.Type == "release-paperwork" || j.Mechanical >= policy.YesAt):
		return Tier(policy.WorkerTiers["s-light"]), "s-light"
	case in.Size == "S":
		return Tier(policy.WorkerTiers["s"]), "s"
	case designOpen || j.RootCause >= policy.YesAt:
		return Tier(policy.WorkerTiers["m-open"]), "m-open"
	case in.Size == "L":
		return Tier(policy.WorkerTiers["l"]), "l"
	default:
		return Tier(policy.WorkerTiers["m"]), "m"
	}
}

// WorkerJudgmentsWithoutJev stands in for Jev when there is no key: every
// Noul absent (0, not uncertain), except what Type and Hint say. docs and
// release-paperwork are mechanical, research is the research role, ui is
// visual, and on size M or L a hint of opus/medium or above leaves design
// open.
func WorkerJudgmentsWithoutJev(in WorkerInput) WorkerJudgments {
	var j WorkerJudgments
	switch in.Type {
	case "docs", "release-paperwork":
		j.Mechanical = 1
	case "research":
		j.Role = "research"
	case "ui":
		j.Visual = 1
	}
	if (in.Size == "M" || in.Size == "L") && in.Hint != nil &&
		(in.Hint.Model == "opus" || in.Hint.Model == "fable") &&
		slices.Index(validEfforts, in.Hint.Effort) >= slices.Index(validEfforts, "medium") {
		j.DesignOpen = 1
	}
	return j
}

// workerRisk is the table's Risk: the code signal, or security or live data
// not clearly "no" (uncertain counts as risk).
func workerRisk(j WorkerJudgments, in WorkerInput) bool {
	return workerCodeRisk(in) || j.Security > policy.NoAt || j.LiveData > policy.NoAt
}

// askWorker asks Jev the worker questions about the redacted brief, one
// request per section when it is long, and combines the sections on the safe
// side: the highest Noul, the lowest for mechanical, and the role answered
// with the highest probability.
func askWorker(ctx context.Context, ask Asker, brief string) (WorkerJudgments, error) {
	qs := make(map[string]typesafe.Question, len(policy.WorkerQuestions))
	for id, q := range policy.WorkerQuestions {
		qs[id] = typesafe.Question(q)
	}
	states, err := SplitState(policy.WorkerStateField, brief, qs)
	if err != nil {
		return WorkerJudgments{}, err
	}
	var j WorkerJudgments
	roleP := -1.0
	for i, state := range states {
		a, err := ask.Ask(ctx, state, qs)
		if err != nil {
			return WorkerJudgments{}, err
		}
		if p := a["role"].Probabilities[a["role"].Choice]; p > roleP {
			j.Role, roleP = a["role"].Choice, p
		}
		if i == 0 {
			j.Mechanical = a["mechanical"].Noul
		}
		j.Mechanical = min(j.Mechanical, a["mechanical"].Noul)
		j.Security = max(j.Security, a["security"].Noul)
		j.LiveData = max(j.LiveData, a["live_data"].Noul)
		j.RootCause = max(j.RootCause, a["root_cause"].Noul)
		j.DesignOpen = max(j.DesignOpen, a["design_open"].Noul)
		j.Visual = max(j.Visual, a["visual"].Noul)
	}
	return j, nil
}

// capTier lowers a hint to policy.LocalCap: fable becomes opus, and an effort
// above the cap's becomes the cap's.
func capTier(t Tier) Tier {
	limit := Tier(policy.LocalCap)
	if t.Model == "fable" {
		t.Model = limit.Model
	}
	if slices.Index(validEfforts, t.Effort) > slices.Index(validEfforts, limit.Effort) {
		t.Effort = limit.Effort
	}
	return t
}

// downshift returns the tier one step down policy.DownshiftLadder; false
// when t is not on it or is its last step.
func downshift(t Tier) (Tier, bool) {
	i := slices.Index(policy.DownshiftLadder, policy.Tier(t))
	if i < 0 || i == len(policy.DownshiftLadder)-1 {
		return t, false
	}
	return Tier(policy.DownshiftLadder[i+1]), true
}

func checkWorkerInput(in WorkerInput) error {
	if in.Size != "S" && in.Size != "M" && in.Size != "L" {
		return fmt.Errorf("route: size %q is not S, M or L", in.Size)
	}
	if in.Force != nil && strings.TrimSpace(in.ForceWhy) == "" {
		return errors.New("route: a forced tier needs a reason (--why)")
	}
	for _, f := range []struct {
		name string
		t    *Tier
	}{{"hint", in.Hint}, {"force", in.Force}} {
		name, t := f.name, f.t
		if t != nil && (!slices.Contains(validModels, t.Model) || !slices.Contains(validEfforts, t.Effort)) {
			return fmt.Errorf("route: %s %s/%s is not a model/effort (models %v, efforts %v)", name, t.Model, t.Effort, validModels, validEfforts)
		}
	}
	return nil
}

// rowReason says why a row matched, for the decision's reasons.
func rowReason(row string, in WorkerInput) string {
	switch row {
	case "local", "local-error":
		if in.Hint == nil {
			return "row " + row + ": no hint, opus/high"
		}
		return fmt.Sprintf("row %s: the coordinator's hint %s/%s, capped at opus/high", row, in.Hint.Model, in.Hint.Effort)
	case "risk", "risk-big":
		if workerCodeRisk(in) {
			return "row " + row + ": the brief or its type names a risky area"
		}
		return "row " + row + ": Jev sees security or live-data risk"
	}
	return fmt.Sprintf("row %s: type %s, size %s", row, in.Type, in.Size)
}

func judgmentMap(j WorkerJudgments) map[string]any {
	m := map[string]any{
		"mechanical": j.Mechanical, "security": j.Security, "live_data": j.LiveData,
		"root_cause": j.RootCause, "design_open": j.DesignOpen, "visual": j.Visual,
	}
	if j.Role != "" {
		m["role"] = j.Role
	}
	return m
}
