package route

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/limits"
	"github.com/IZZY-Agency/quartermaster/internal/privacy"
	"github.com/IZZY-Agency/quartermaster/internal/typesafe"
)

// A forced worker pick is judged like an unforced one, for the record only:
// the record keeps the row and tier the table would have picked.
func TestForceKeepsTablePick(t *testing.T) {
	ask, gate := jev("implementation", nil), &fakeGate{}
	in := WorkerInput{Brief: "add a page", Type: "feature", Size: "M", Force: tier("opus", "high"), ForceWhy: "owner asked"}
	d, err := DecideWorker(context.Background(), in, ask, gate, limits.ClaudeState{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Row != "force" || d.Tier != *in.Force {
		t.Fatalf("the forced pick changed: %s %+v", d.Row, d.Tier)
	}
	if gate.calls != 1 || len(ask.states) != 1 {
		t.Errorf("gate calls %d, Jev calls %d, want 1 and 1", gate.calls, len(ask.states))
	}
	want := TablePick{Row: "m", Tier: Tier{"sonnet", "high"}}
	if d.Table == nil || *d.Table != want {
		t.Errorf("table = %+v, want %+v", d.Table, want)
	}
	if d.Judgments == nil || d.JevOff || d.Local {
		t.Errorf("judgments %v, jev off %v, local %v", d.Judgments, d.JevOff, d.Local)
	}
	if !hasReason(d, "owner asked") {
		t.Errorf("reasons = %v", d.Reasons)
	}
}

// A judgment that fails, or a brief kept local, never fails or changes the
// forced pick; the record says the table's pick was not judged.
func TestForceWithoutJudgment(t *testing.T) {
	in := WorkerInput{Brief: "add a page", Type: "feature", Size: "M", Hint: tier("sonnet", "low"), Force: tier("fable", "max"), ForceWhy: "owner asked"}
	for name, c := range map[string]struct {
		ask   Asker
		gate  Gater
		row   string
		table Tier
		local bool
		off   bool
	}{
		"Jev fails":  {ask: &fakeAsker{answer: noAnswer}, gate: &fakeGate{}, row: "local-error", table: Tier{"opus", "high"}},
		"gate fails": {ask: jev("implementation", nil), gate: &fakeGate{err: errors.New("no helper")}, row: "local-error", table: Tier{"opus", "high"}},
		"kept local": {ask: jev("implementation", nil), gate: &fakeGate{res: &privacy.Result{Local: true, Reason: "private"}}, row: "local", table: Tier{"opus", "high"}, local: true},
		"no key":     {row: "m", table: Tier{"sonnet", "high"}, off: true},
	} {
		d, err := DecideWorker(context.Background(), in, c.ask, c.gate, limits.ClaudeState{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if d.Row != "force" || d.Tier != *in.Force {
			t.Errorf("%s: the forced pick changed: %s %+v", name, d.Row, d.Tier)
		}
		if want := (TablePick{Row: c.row, Tier: c.table}); d.Table == nil || *d.Table != want {
			t.Errorf("%s: table = %+v, want %+v", name, d.Table, want)
		}
		if d.Judgments != nil || d.Local != c.local || d.JevOff != c.off {
			t.Errorf("%s: judgments %v, local %v, jev off %v", name, d.Judgments, d.Local, d.JevOff)
		}
	}
}

// The table's pick of a forced worker takes the downshift the table would
// have taken.
func TestForceTablePickDownshifts(t *testing.T) {
	in := WorkerInput{Brief: "add a page", Type: "feature", Size: "M", Force: tier("opus", "high"), ForceWhy: "owner asked"}
	d, err := DecideWorker(context.Background(), in, jev("implementation", nil), &fakeGate{}, limits.ClaudeState{Known: true, FiveHourUsed: 99})
	if err != nil {
		t.Fatal(err)
	}
	if want := (TablePick{Row: "m", Tier: Tier{"sonnet", "medium"}}); d.Table == nil || *d.Table != want || d.Tier != *in.Force {
		t.Errorf("tier %+v, table %+v, want %+v", d.Tier, d.Table, want)
	}
}

// A pick the coordinator's hint decided keeps the table's pick without it; a
// pick the table made alone keeps nothing.
func TestHintKeepsTablePick(t *testing.T) {
	local := &fakeGate{res: &privacy.Result{Local: true, Reason: "private"}}
	for name, c := range map[string]struct {
		in   WorkerInput
		ask  Asker
		gate Gater
		want *TablePick
	}{
		"local row, hint": {in: WorkerInput{Type: "feature", Size: "M", Hint: tier("sonnet", "low")},
			ask: jev("implementation", nil), gate: local, want: &TablePick{Row: "local", Tier: Tier{"opus", "high"}}},
		// Recorded with no hint too, so that a local row with no table pick
		// always means a Record from before it was kept.
		"local row, no hint": {in: WorkerInput{Type: "feature", Size: "M"},
			ask: jev("implementation", nil), gate: local, want: &TablePick{Row: "local", Tier: Tier{"opus", "high"}}},
		"failed, hint": {in: WorkerInput{Type: "feature", Size: "M", Hint: tier("fable", "max")},
			ask: &fakeAsker{answer: noAnswer}, gate: &fakeGate{}, want: &TablePick{Row: "local-error", Tier: Tier{"opus", "high"}}},
		"no key, hint leaves design open": {in: WorkerInput{Type: "feature", Size: "M", Hint: tier("opus", "high")},
			want: &TablePick{Row: "m", Tier: Tier{"sonnet", "high"}}},
		// An open design changes neither research's row nor its tier.
		"no key, hint opens a research design": {in: WorkerInput{Type: "research", Size: "M", Hint: tier("opus", "medium")}},
		// The tier is risk's, but the row keeps its own name.
		"no key, hint makes risk big": {in: WorkerInput{Type: "migration", Size: "M", Hint: tier("opus", "medium")},
			want: &TablePick{Row: "risk", Tier: Tier{"opus", "high"}}},
		"no key, hint changes nothing": {in: WorkerInput{Type: "feature", Size: "S", Hint: tier("opus", "high")}},
		"no key, no hint":              {in: WorkerInput{Type: "feature", Size: "M"}},
		"Jev judged, hint unused":      {in: WorkerInput{Type: "feature", Size: "M", Hint: tier("fable", "max")}, ask: jev("implementation", nil), gate: &fakeGate{}},
	} {
		c.in.Brief = "add a page"
		d, err := DecideWorker(context.Background(), c.in, c.ask, c.gate, limits.ClaudeState{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		switch {
		case c.want == nil && d.Table != nil:
			t.Errorf("%s: table = %+v, want none", name, d.Table)
		case c.want != nil && (d.Table == nil || *d.Table != *c.want):
			t.Errorf("%s: table = %+v, want %+v", name, d.Table, c.want)
		}
	}
}

// A forced review keeps the table's row and both its tiers.
func TestReviewForceKeepsTablePick(t *testing.T) {
	in := ReviewInput{Prompt: "review it", Round: 1, DiffLines: 50, DiffFiles: 2, Force: tier("fable", "max")}
	claude := limits.ClaudeState{Known: true, FiveHourUsed: 99}
	d, err := DecideReview(context.Background(), in, reviewJev(0, 0), &fakeGate{}, codexOn, claude)
	if err != nil {
		t.Fatal(err)
	}
	unforced := in
	unforced.Force = nil
	u, err := DecideReview(context.Background(), unforced, reviewJev(0, 0), &fakeGate{}, codexOn, claude)
	if err != nil {
		t.Fatal(err)
	}
	if u.Table != nil {
		t.Errorf("an unforced review keeps a table pick: %+v", u.Table)
	}
	if d.Table == nil || d.Table.Row != u.Row || d.Table.Tier != u.Tier || d.Table.Codex == nil || *d.Table.Codex != *u.Codex {
		t.Errorf("table = %+v, want the unforced pick %s %+v %+v", d.Table, u.Row, u.Tier, u.Codex)
	}
	if !slices.Contains(u.Reasons, ReasonDownshift) || d.Tier != *in.Force {
		t.Errorf("unforced reasons %v, forced tier %+v", u.Reasons, d.Tier)
	}

	// A forced Codex tier leaves the table's one in the record.
	in = ReviewInput{Prompt: "review it", Round: 1, DiffLines: 50, DiffFiles: 2, ForceCodex: codexTier("gpt-6.2-astra", "high")}
	d, err = DecideReview(context.Background(), in, nil, nil, codexOn, limits.ClaudeState{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Table == nil || d.Table.Codex == nil || *d.Table.Codex != (CodexTier{"gpt-6.2-sol", "medium"}) || *d.Codex != *in.ForceCodex {
		t.Errorf("table = %+v, codex = %+v", d.Table, d.Codex)
	}
}

// A Record from before the table pick loads, without one; a new one keeps it,
// and nothing of the brief with it.
func TestTablePickRoundTrip(t *testing.T) {
	var old Record
	line, err := os.ReadFile("testdata/record-without-table.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(line, &old); err != nil {
		t.Fatal(err)
	}
	if old.Decision == nil || old.Decision.Table != nil {
		t.Fatalf("old decision = %+v", old.Decision)
	}
	b, err := json.Marshal(Decision{Kind: "worker", Row: "force", Table: &TablePick{Row: "m", Tier: Tier{"sonnet", "high"}}})
	if err != nil {
		t.Fatal(err)
	}
	var d Decision
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	if d.Table == nil || *d.Table != (TablePick{Row: "m", Tier: Tier{"sonnet", "high"}}) {
		t.Errorf("%s -> %+v", b, d.Table)
	}
}

// noAnswer is a Jev that answers nothing.
func noAnswer(int) (map[string]typesafe.Answer, error) { return nil, errors.New("no answer") }

// The gate and Jev may quote the brief in an error. None of it reaches a forced
// pick's record, which says only which of the two gave no judgment.
func TestForceRecordCarriesNoErrorText(t *testing.T) {
	const quoted = "quoted-brief-text"
	in := WorkerInput{Brief: "add a page", Type: "feature", Size: "M", Force: tier("opus", "high"), ForceWhy: "owner asked"}
	fail := func(int) (map[string]typesafe.Answer, error) { return nil, errors.New(quoted) }
	for name, c := range map[string]struct {
		ask  Asker
		gate Gater
		want string
	}{
		"gate fails": {ask: jev("implementation", nil), gate: &fakeGate{err: errors.New(quoted)}, want: reasonGateFailed},
		"Jev fails":  {ask: &fakeAsker{answer: fail}, gate: &fakeGate{}, want: reasonJevFailed},
		"kept local": {ask: jev("implementation", nil), gate: &fakeGate{res: &privacy.Result{Local: true, Reason: quoted}}, want: reasonKeptLocal},
	} {
		d, err := DecideWorker(context.Background(), in, c.ask, c.gate, limits.ClaudeState{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), quoted) {
			t.Errorf("%s: the record carries the error's text: %.300s", name, b)
		}
		if want := "the table's pick was not judged: " + c.want; !slices.Contains(d.Reasons, want) {
			t.Errorf("%s: reasons = %q, want %q", name, d.Reasons, want)
		}
	}
}

// A forced review's record carries none of the error's text either.
func TestForcedReviewCarriesNoErrorText(t *testing.T) {
	const quoted = "quoted-prompt-text"
	fail := func(int) (map[string]typesafe.Answer, error) { return nil, errors.New(quoted) }
	for name, c := range map[string]struct {
		ask   Asker
		gate  Gater
		force *Tier
		codex *CodexTier
		want  string
	}{
		"gate fails, forced tier":  {ask: reviewJev(0, 0), gate: &fakeGate{err: errors.New(quoted)}, force: tier("fable", "max"), want: reasonGateFailed},
		"Jev fails, forced tier":   {ask: &fakeAsker{answer: fail}, gate: &fakeGate{}, force: tier("fable", "max"), want: reasonJevFailed},
		"gate fails, forced codex": {ask: reviewJev(0, 0), gate: &fakeGate{err: errors.New(quoted)}, codex: codexTier("gpt-6.2-astra", "high"), want: reasonGateFailed},
	} {
		in := ReviewInput{Prompt: "review it", Round: 1, DiffLines: 50, DiffFiles: 2, Force: c.force, ForceCodex: c.codex}
		d, err := DecideReview(context.Background(), in, c.ask, c.gate, codexOn, limits.ClaudeState{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if slices.ContainsFunc(d.Reasons, func(r string) bool { return strings.Contains(r, quoted) }) || !slices.Contains(d.Reasons, c.want) {
			t.Errorf("%s: reasons = %q, want %q and none of the error", name, d.Reasons, c.want)
		}
	}
}

// stuckGate is a gate that answers only when released, whatever its context
// says: a helper's own child can keep its pipes open after the helper is
// killed.
type stuckGate chan struct{}

func (g stuckGate) Gate(context.Context, string) (privacy.Result, error) {
	<-g
	return privacy.Result{}, errors.New("released")
}

// Forcing what the hint had already moved the table to still keeps the pick
// without either.
func TestForceOverHintKeepsUnhintedPick(t *testing.T) {
	in := WorkerInput{Brief: "add a page", Type: "feature", Size: "M", Hint: tier("opus", "medium"), Force: tier("opus", "medium"), ForceWhy: "owner asked"}
	d, err := DecideWorker(context.Background(), in, nil, nil, limits.ClaudeState{})
	if err != nil {
		t.Fatal(err)
	}
	if want := (TablePick{Row: "m", Tier: Tier{"sonnet", "high"}}); d.Table == nil || *d.Table != want {
		t.Errorf("table = %+v, want %+v", d.Table, want)
	}
}

// An old Record with no table pick that only the hint can have decided is
// told apart: with Jev off, nothing else leaves a design open. The research
// tiers here are the ones of 0.6.3 and earlier, whatever the table picks now.
func TestHintOnlyWithoutJev(t *testing.T) {
	downshifted := []string{ReasonJevOff, "row research: type research, size M", ReasonDownshift}
	for name, c := range map[string]struct {
		d    Decision
		size string
		want bool
	}{
		"m-open":                {Decision{Kind: "worker", JevOff: true, Row: "m-open"}, "M", true},
		"research, open tier":   {Decision{Kind: "worker", JevOff: true, Row: "research", Tier: Tier{"opus", "medium"}}, "L", true},
		"research, downshifted": {Decision{Kind: "worker", JevOff: true, Row: "research", Tier: Tier{"sonnet", "high"}, Reasons: downshifted}, "M", true},
		// A Record of 0.7.0 on: research is opus/high, and one step down it
		// has the old open design's tier, which the downshift reason tells apart.
		"research, today":       {Decision{Kind: "worker", JevOff: true, Row: "research", Tier: Tier{"opus", "high"}}, "M", false},
		"research, today, down": {Decision{Kind: "worker", JevOff: true, Row: "research", Tier: Tier{"opus", "medium"}, Reasons: downshifted}, "M", false},
		"research, plain":       {Decision{Kind: "worker", JevOff: true, Row: "research", Tier: Tier{"sonnet", "medium"}}, "M", false},
		"research, plain, down": {Decision{Kind: "worker", JevOff: true, Row: "research", Tier: Tier{"sonnet", "low"}}, "M", false},
		"risk-big, size M":      {Decision{Kind: "worker", JevOff: true, Row: "risk-big"}, "M", true},
		"risk-big, size L":      {Decision{Kind: "worker", JevOff: true, Row: "risk-big"}, "L", false},
		"m":                     {Decision{Kind: "worker", JevOff: true, Row: "m"}, "M", false},
		"m-open judged":         {Decision{Kind: "worker", Row: "m-open"}, "M", false},
		"review":                {Decision{Kind: "review", JevOff: true, Row: "risk"}, "", false},
	} {
		if got := HintOnly(c.d, c.size); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
