package up

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// A restored worker in agterm is quiet as its Record says, and a Record from
// before the choice follows the config's default (Deps.WorkersQuiet).
func TestRestoredWorkerQuietAsRecorded(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name         string
		attended     *bool
		configQuiet  bool
		wantQuiet    bool
		wantAttended *bool
	}{
		{"recorded quiet", &no, false, true, &no},
		{"recorded attended", &yes, true, false, &yes},
		// A fresh restart records the choice it was started with.
		{"old record, config quiet", nil, true, true, &no},
		{"old record, config attended", nil, false, false, &yes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _, d, _, logged := workerFresh(t)
			d.WorkersQuiet = tc.configQuiet
			recs := w.largeRecs(now.Add(-4 * time.Hour))
			recs[0].Decision.Attended = tc.attended
			steps := w.plan(t, recs, coordRuns)
			o := outcomeOf(t, Apply(context.Background(), &w.project, steps, d), "w-large")
			if o.Err != nil {
				t.Fatal(o.Err)
			}
			if got := workerDecision(*logged, "w-large"); got == nil || !samePtr(got.Attended, tc.wantAttended) {
				t.Errorf("the new Record's decision %+v, want attended %v", got, tc.wantAttended)
			}
			script := readFile(t, o.Script)
			for _, word := range []string{" AGTERM_STATUS_WRAPPER=true ", "notifications_disabled"} {
				if strings.Contains(script, word) != tc.wantQuiet {
					t.Errorf("script has %q = %v, want %v:\n%s", word, !tc.wantQuiet, tc.wantQuiet, script)
				}
			}
		})
	}
}

func samePtr(a, b *bool) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// workerDecision is the decision of the last worker Record named name.
func workerDecision(recs []route.Record, name string) *route.Decision {
	var d *route.Decision
	for _, r := range recs {
		if r.Kind == "worker" && r.Name == name {
			d = r.Decision
		}
	}
	return d
}
