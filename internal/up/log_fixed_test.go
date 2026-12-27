package up

import (
	"slices"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// A start an earlier qm up reserved can hold a reason with an error's text;
// the Record qm up logs for it holds the fixed words.
func TestRecoverStartsLogsFixedReasons(t *testing.T) {
	setState(t)
	w := newWorld(t)
	w.project.Starting = map[string]route.Record{"sid-x": {
		Kind: "worker", Name: "w-x", ClaudeSession: "sid-x",
		Decision: &route.Decision{Kind: "worker", Reasons: []string{"Jev failed: quoted-text", "row: feature M"}},
	}}
	var logged []route.Record
	d := Deps{Log: func(r route.Record) error { logged = append(logged, r); return nil }}
	if _, _, err := RecoverStarts(&w.project, nil, d); err != nil {
		t.Fatal(err)
	}
	if len(logged) != 1 || !slices.Equal(logged[0].Decision.Reasons, []string{"Jev did not answer", "row: feature M"}) {
		t.Errorf("logged %+v", logged)
	}
}
