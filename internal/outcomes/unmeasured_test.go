package outcomes

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// Replies with no usage block measure nothing; a usage block of zeros does.
func TestTranscriptWithoutUsage(t *testing.T) {
	for line, want := range map[string]bool{
		`{"type":"assistant","message":{"id":"a","model":"claude-sonnet-5-5","content":[]}}`:                            true,
		`{"type":"assistant","message":{"id":"a","model":"claude-sonnet-5-5","content":[],"usage":{"input_tokens":0}}}`: false,
	} {
		tr, err := ParseTranscript(strings.NewReader(line))
		if err != nil {
			t.Fatal(err)
		}
		if tr.Unmeasured != want {
			t.Errorf("%s: unmeasured %v, want %v", line, tr.Unmeasured, want)
		}
	}
}

func TestReportWithoutUsage(t *testing.T) {
	r := pick("m", tierOf("sonnet", "high"), nil)
	r.Session = "coord"
	unmeasured := func() (Transcript, bool) { return Transcript{Unmeasured: true}, true }
	out := written(Build(Input{
		Records: []route.Record{r},
		Worker:  func(route.Record) (Transcript, bool) { return unmeasured() },
		Session: func(string) (Transcript, bool) { return Transcript{Unmeasured: true, LastReply: day}, true },
		PR:      func(string) (PR, bool) { return PR{}, false },
	}))
	wantLines(t, out,
		"sonnet/high 1 n/a 0 n/a 0",
		"workers: 1, API-equivalent cost no data",
		"w feature sonnet/high n/a n/a 0 0 0 0 0 n/a",
		"coord n/a 0 n/a",
	)
}

// baselineText is the written baseline of in, with runs of spaces cut to one.
func baselineText(in BaselineInput) string {
	var b bytes.Buffer
	ComputeBaseline(in).Write(&b)
	var out []string
	for _, l := range strings.Split(b.String(), "\n") {
		out = append(out, strings.Join(strings.Fields(l), " "))
	}
	return strings.Join(out, "\n")
}

// A session with no priced message is no $0 sample of the cost, nor one with
// no usage of the peak context.
func TestBaselineUnpricedSessions(t *testing.T) {
	session := func(ty string, tr Transcript) BaselineSession {
		return BaselineSession{Type: ty, Rounds: -1, Transcript: tr}
	}
	priced := session("feature", Transcript{Cost: 4, PeakContext: 1000})
	unpriced := session("feature", Transcript{UnknownModels: 1, PeakContext: 3000})
	silent := session("feature", Transcript{Unmeasured: true})
	wantLines(t, baselineText(BaselineInput{Sessions: []BaselineSession{priced, unpriced, silent}}),
		"baseline: 3 worker sessions, API-equivalent cost $4.00",
		"feature $4.00 2000 0.0 no data no data",
	)
	wantLines(t, baselineText(BaselineInput{Sessions: []BaselineSession{unpriced, silent}}),
		"baseline: 2 worker sessions, API-equivalent cost no data",
		"feature no data 3000 0.0 no data no data",
	)
}

// With the transcripts gone, the P1+P2 medians of the decision log are still
// the ones the flags compare with, so they are shown.
func TestBaselineOfFindingsOnly(t *testing.T) {
	at := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	recs := []route.Record{
		{Time: at, Kind: "worker", Type: "fix", Project: "p", Branch: "b"},
		{Time: at.Add(time.Hour), Kind: "review", Project: "p", Branch: "b", Round: 1, Detail: `{"verdict":"pass","p1":1,"p2":2}`},
	}
	in := BaselineInput{Records: recs, Before: at.Add(24 * time.Hour)}
	wantLines(t, baselineText(in),
		"baseline: 0 worker sessions, API-equivalent cost no data",
		"fix no data no data no data no data 3.0",
	)
	if ComputeBaseline(in).untypedOnly() {
		t.Error("a typed P1+P2 median called untyped")
	}
	wantLines(t, baselineText(BaselineInput{}), "baseline: no data (no worker session before the cutoff)")
}
