package outcomes

import (
	"bytes"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

func tierOf(model, effort string) route.Tier { return route.Tier{Model: model, Effort: effort} }

// pick is a worker Record of a decision with row and tier whose table pick is
// table (nil: none recorded).
func pick(row string, tier route.Tier, table *route.TablePick) route.Record {
	return route.Record{Kind: "worker", Name: "w", Type: "feature",
		Decision: &route.Decision{Kind: "worker", Row: row, Tier: tier, Table: table}}
}

// written is the report's text with runs of spaces cut to one.
func written(rep Report) string {
	var b bytes.Buffer
	rep.Write(&b)
	var out []string
	for _, l := range strings.Split(b.String(), "\n") {
		out = append(out, strings.Join(strings.Fields(l), " "))
	}
	return strings.Join(out, "\n")
}

func wantLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains("\n"+out+"\n", "\n"+l+"\n") {
			t.Errorf("no line %q in:\n%s", l, out)
		}
	}
}

func TestOverridesByRow(t *testing.T) {
	m := &route.TablePick{Row: "m", Tier: tierOf("sonnet", "high")}
	recs := []route.Record{
		pick("m", tierOf("sonnet", "high"), nil),
		pick("force", tierOf("opus", "high"), m),
		pick("force", tierOf("opus", "high"), m),
		pick("force", tierOf("opus", "xhigh"), m),
		// A lower model is weaker whatever its effort.
		pick("force", tierOf("haiku", "max"), m),
		// Forced to the table's own tier: a pick of the row, not an override.
		pick("force", tierOf("sonnet", "high"), m),
		// The hint decided it, and lower than the table without it.
		pick("local", tierOf("sonnet", "low"), &route.TablePick{Row: "local", Tier: tierOf("opus", "high")}),
		// Older Records: no table pick, so never guessed.
		pick("force", tierOf("opus", "high"), nil),
		pick("local-error", tierOf("sonnet", "low"), nil),
	}
	out := written(Build(input(recs, nil)))
	wantLines(t, out,
		"OVERRIDES",
		"KIND TABLE ROW PICKS OVERRIDDEN STRONGER WEAKER MOST OFTEN TO",
		"worker local 1 1 0 1 sonnet/low (1)",
		"worker m 6 4 3 1 opus/high (2)",
		"not recorded: 2 forced or hint-decided pick(s) with no table pick; they are in no row, so the counts can be too low",
	)
}

func TestOverridesOfReviews(t *testing.T) {
	sol := &route.CodexTier{Model: "gpt-6.2-sol", Effort: "medium"}
	small := &route.TablePick{Row: "small", Tier: tierOf("sonnet", "high"), Codex: sol}
	review := func(tier route.Tier, codex *route.CodexTier, detail string) route.Record {
		return route.Record{Kind: "review", Detail: detail,
			Decision: &route.Decision{Kind: "review", Row: "force", Tier: tier, Codex: codex, Table: small}}
	}
	recs := []route.Record{
		review(tierOf("sonnet", "high"), &route.CodexTier{Model: "gpt-6.2-astra", Effort: "low"}, `{"verdict":"pass"}`),
		// No Codex left on the Record: Claude ran.
		review(tierOf("sonnet", "low"), nil, `{"verdict":"pass"}`),
		// Codex ran, on the table's tier: the forced Claude fallback ran
		// nothing, so it overrode nothing.
		review(tierOf("fable", "max"), sol, `{"verdict":"pass"}`),
		// A reviewer session logs a review and a worker Record of one pick:
		// the worker Record counts it.
		review(tierOf("fable", "high"), nil, `{"verdict":"session"}`),
		{Kind: "worker", Type: "review", Decision: &route.Decision{Kind: "review", Row: "force", Tier: tierOf("fable", "high"),
			Table: &route.TablePick{Row: "small", Tier: tierOf("sonnet", "high")}}},
	}
	out := written(Build(input(recs, nil)))
	wantLines(t, out, "review small 4 3 2 1 codex gpt-6.2-astra/low (1)")
	if strings.Contains(out, "not recorded") {
		t.Errorf("output:\n%s", out)
	}
}

// A copy of a worker Record (qm up's replacement, or the one that restates a
// resumed session's profile) is no new pick.
func TestOverridesCountOriginalOnly(t *testing.T) {
	orig := pick("force", tierOf("opus", "high"), &route.TablePick{Row: "m", Tier: tierOf("sonnet", "high")})
	orig.ClaudeSession = "a"
	replacement := orig
	replacement.ClaudeSession, replacement.Replaces = "b", "a"
	restated := replacement
	restated.Replaces = ""
	wantLines(t, written(Build(input([]route.Record{orig, orig, replacement, restated}, nil))), "worker m 1 1 1 0 opus/high (1)")

	// The original is before the window: its copies in it count nothing.
	in := input([]route.Record{orig, replacement, restated}, nil)
	in.Earlier = []route.Record{orig}
	if out := written(Build(in)); strings.Contains(out, "OVERRIDES") {
		t.Errorf("a copy counted as a pick:\n%s", out)
	}
}

// With forced picks and no table pick recorded, the rows keep their picks but
// how many were overridden is unknown, not 0.
func TestOverridesNotRecorded(t *testing.T) {
	out := written(Build(input([]route.Record{
		pick("m", tierOf("sonnet", "high"), nil),
		pick("force", tierOf("opus", "high"), nil),
	}, nil)))
	wantLines(t, out, "OVERRIDES", "worker m 1 n/a n/a n/a n/a",
		"not recorded: 1 forced or hint-decided pick(s) with no table pick; they are in no row, so the counts can be too low")
	out = written(Build(input([]route.Record{pick("force", tierOf("opus", "high"), nil)}, nil)))
	wantLines(t, out, "OVERRIDES", "no data: not recorded for 1 forced or hint-decided pick(s)")
	if strings.Contains(out, "OVERRIDDEN") {
		t.Errorf("a table with no row:\n%s", out)
	}
	// An old Record that only the hint can have decided is not counted as
	// taken.
	old := pick("m-open", tierOf("opus", "medium"), nil)
	old.Size, old.Decision.JevOff = "M", true
	wantLines(t, written(Build(input([]route.Record{old}, nil))), "no data: not recorded for 1 forced or hint-decided pick(s)")
	if out := written(Build(input(nil, nil))); strings.Contains(out, "OVERRIDES") {
		t.Errorf("overrides of no pick:\n%s", out)
	}
}

// Figures with nothing behind them are n/a, never 0.
func TestNoDataIsNotZero(t *testing.T) {
	in := input([]route.Record{pick("m", tierOf("sonnet", "high"), nil)}, nil)
	in.Worker = func(route.Record) (Transcript, bool) { return Transcript{}, false }
	out := written(Build(in))
	wantLines(t, out,
		"sonnet/high 1 n/a n/a n/a n/a",
		"workers: 1, API-equivalent cost no data",
		"w feature sonnet/high n/a n/a n/a n/a n/a n/a 0 n/a",
	)

	// A transcript, and a pull request gh could not describe.
	in.Worker = func(route.Record) (Transcript, bool) { return Transcript{Cost: 2, PRURLs: []string{"u"}}, true }
	out = written(Build(in))
	wantLines(t, out,
		"sonnet/high 1 $2.00 n/a n/a 0",
		"w feature sonnet/high $2.00 0 0 1 n/a n/a 0 n/a",
	)

	// A model with no price: the cost is unknown, not $0.
	in.Worker = func(route.Record) (Transcript, bool) { return Transcript{UnknownModels: 3}, true }
	out = written(Build(in))
	wantLines(t, out,
		"sonnet/high 1 n/a 0 n/a 0",
		"workers: 1, API-equivalent cost no data",
	)
}

func TestBaselineNoData(t *testing.T) {
	// One untyped session, no reviews anywhere.
	b := ComputeBaseline(BaselineInput{Sessions: []BaselineSession{{Rounds: -1, Transcript: Transcript{Cost: 3, PeakContext: 10}}}})
	var buf bytes.Buffer
	b.Write(&buf)
	if got := strings.Join(strings.Fields(buf.String()), " "); !strings.Contains(got, "untyped $3.00 10 0.0 no data no data") {
		t.Errorf("baseline:\n%s", buf.String())
	}
	out := written(Build(input([]route.Record{pick("m", tierOf("sonnet", "high"), nil)}, b)))
	wantLines(t, out, "note: the baseline sessions have no task type, so the two sides cannot be compared row by row; flags use the overall medians")

	buf.Reset()
	empty := ComputeBaseline(BaselineInput{})
	empty.Write(&buf)
	if buf.String() != "baseline: no data (no worker session before the cutoff)\n" {
		t.Errorf("empty baseline: %q", buf.String())
	}
	out = written(Build(input(nil, empty)))
	wantLines(t, out, "note: the baseline has no sessions, so nothing is compared with it")

	typed := ComputeBaseline(BaselineInput{Sessions: []BaselineSession{{Type: "feature", Rounds: 0}}})
	if out := written(Build(input(nil, typed))); strings.Contains(out, "row by row") {
		t.Errorf("a typed baseline compares by row:\n%s", out)
	}
}

// A worker with no review whose findings were read says nothing of findings:
// it is not a 0 in the median, and not compared.
func TestNoReviewIsNoFindingsData(t *testing.T) {
	recs := []route.Record{worker("a", "feature", "sonnet", "high"), worker("b", "feature", "sonnet", "high"), review("b-b", 1, 2, 0)}
	b := ComputeBaseline(BaselineInput{Records: recs, Before: recs[0].Time.Add(1)})
	if b.Findings["feature"] != 2 {
		t.Errorf("median P1+P2 = %v, want 2: the unreviewed worker is not a 0", b.Findings["feature"])
	}
	if b := ComputeBaseline(BaselineInput{Records: recs[:1], Before: recs[0].Time.Add(1)}); b.HasFindings {
		t.Errorf("findings data from a worker with no review: %+v", b)
	}
}
