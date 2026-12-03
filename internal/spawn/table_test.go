package spawn

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/limits"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// A forced worker's Record keeps the table's own pick, and nothing of the
// brief.
func TestForcedWorkerLogsTablePick(t *testing.T) {
	hermetic(t)
	repo := repoWith(t, "README.md")
	req := request(t, repo, "docs")
	req.Force, req.ForceWhy = &route.Tier{Model: "opus", Effort: "high"}, "owner asked"
	if _, err := Worker(context.Background(), req, testDeps(&fakeLauncher{})); err != nil {
		t.Fatal(err)
	}
	recs := records(t)
	if len(recs) != 1 || recs[0].Decision == nil {
		t.Fatalf("records = %+v", recs)
	}
	d := recs[0].Decision
	want := route.TablePick{Row: "s-light", Tier: route.Tier{Model: "sonnet", Effort: "low"}}
	if d.Row != "force" || d.Tier != *req.Force || d.Table == nil || *d.Table != want {
		t.Errorf("decision %s %+v, table %+v, want %+v", d.Row, d.Tier, d.Table, want)
	}
	b, err := json.Marshal(recs[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "Rename the helper") {
		t.Errorf("the brief reached the log: %s", b)
	}
}

// A reviewer session runs on Claude, so the table's pick in its Records has
// no Codex tier either.
func TestForcedReviewSessionTablePickDropsCodex(t *testing.T) {
	hermetic(t)
	repo := repoWith(t, "README.md")
	git(t, repo, "update-ref", "refs/remotes/origin/main", "main")
	git(t, repo, "checkout", "-q", "-b", "feature")
	deps := testDeps(&fakeLauncher{})
	deps.Codex = func() limits.CodexState { return limits.CodexState{Available: true, UsageKnown: true, UsedPercent: 10} }
	req := request(t, repo, "review")
	req.Force, req.ForceWhy = &route.Tier{Model: "fable", Effort: "high"}, "owner asked"
	if _, err := Worker(context.Background(), req, deps); err != nil {
		t.Fatal(err)
	}
	recs := records(t)
	if len(recs) != 2 {
		t.Fatalf("records = %+v, want a review and a worker record", recs)
	}
	for _, r := range recs {
		d := r.Decision
		if d == nil || d.Table == nil || d.Table.Row != "small" || d.Table.Tier != (route.Tier{Model: "sonnet", Effort: "high"}) || d.Table.Codex != nil {
			t.Errorf("%s record: row %s, table %+v", r.Kind, d.Row, d.Table)
		}
	}
}
