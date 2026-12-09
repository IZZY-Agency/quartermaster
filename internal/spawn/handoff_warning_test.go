package spawn

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// TestWorkerHandoffWarning: the decision and its logged record carry the
// handoff signal when the spawn has one and the switch is on; the pick and
// the launch are the same either way.
func TestWorkerHandoffWarning(t *testing.T) {
	sonnet := &route.Tier{Model: "sonnet", Effort: "medium"}
	opus := &route.Tier{Model: "opus", Effort: "high"}
	cases := []struct {
		name, typ, size string
		force           *route.Tier
		off             bool
		want            string
	}{
		{name: "feature L", typ: "feature", size: "L", want: "feature/L"},
		{name: "row m", typ: "fix", size: "M", want: "row m"},
		{name: "none", typ: "fix", size: "L"},
		{name: "forced feature L", typ: "feature", size: "L", force: opus, want: "feature/L"},
		{name: "forced feature M", typ: "feature", size: "M", force: opus},
		{name: "switched off", typ: "feature", size: "L", off: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hermetic(t)
			l := &fakeLauncher{}
			deps := testDeps(l)
			if c.off {
				no := false
				deps.Config.Worker.HandoffWarning = &no
			}
			req := request(t, repoWith(t, "README.md"), c.typ)
			req.Size, req.Hint, req.Force = c.size, sonnet, c.force
			if c.force != nil {
				req.ForceWhy = "a test"
			}
			res, err := Worker(context.Background(), req, deps)
			if err != nil {
				t.Fatal(err)
			}
			if len(l.specs) != 1 {
				t.Fatalf("launched %d sessions", len(l.specs))
			}
			if got := res.Decision.HandoffWarning; got != c.want {
				t.Errorf("decision's warning %q, want %q", got, c.want)
			}
			recs := records(t)
			if len(recs) != 1 || recs[0].Decision == nil {
				t.Fatalf("logged %+v", recs)
			}
			if got := recs[0].Decision.HandoffWarning; got != c.want {
				t.Errorf("logged warning %q, want %q", got, c.want)
			}
			// The warning changes no pick: the same spawn with the switch off
			// picks the same tier and row.
			hermetic(t)
			no := false
			deps.Config.Worker.HandoffWarning = &no
			req.Cwd = repoWith(t, "README.md")
			req.Brief = writeFile(t, filepath.Join(t.TempDir(), "brief.md"), "Rename the helper in one file.\n")
			off, err := Worker(context.Background(), req, deps)
			if err != nil {
				t.Fatal(err)
			}
			if off.Decision.Tier != res.Decision.Tier || off.Decision.Row != res.Decision.Row || off.Decision.HandoffWarning != "" {
				t.Errorf("with the warning %s %+v, without %s %+v", res.Decision.Row, res.Decision.Tier, off.Decision.Row, off.Decision.Tier)
			}
		})
	}
}
