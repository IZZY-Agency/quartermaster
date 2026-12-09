package route

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHandoffSignal(t *testing.T) {
	cases := []struct {
		name, typ, size, row, want string
	}{
		{"feature L", "feature", "L", "l", "feature/L"},
		{"ui L", "ui", "L", "ui", "ui/L"},
		{"migration L", "migration", "L", "l", "migration/L"},
		{"row risk-big", "fix", "M", "risk-big", "row risk-big"},
		{"row m", "fix", "M", "m", "row m"},
		{"none: feature M", "feature", "M", "m-open", ""},
		{"none: fix L", "fix", "L", "l", ""},
		{"none: research", "research", "L", "research", ""},
		{"none: feature S", "feature", "S", "s", ""},
		// Several signals: the strongest, risk-big (63%) over feature/L (55%).
		{"feature L in risk-big", "feature", "L", "risk-big", "row risk-big"},
		{"ui L in risk-big", "ui", "L", "risk-big", "row risk-big"},
		// A forced pick has no row: only type and size count.
		{"forced feature L", "feature", "L", "force", "feature/L"},
		{"forced feature M", "feature", "M", "force", ""},
		// A review is never warned, whatever its row.
		{"review L", "review", "L", "m", ""},
		{"review risk-big", "review", "L", "risk-big", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Decision{Kind: "worker", Row: c.row}
			if got := HandoffSignal(d, c.typ, c.size); got != c.want {
				t.Errorf("HandoffSignal(row %s, %s/%s) = %q, want %q", c.row, c.typ, c.size, got, c.want)
			}
		})
	}
}

func TestHandoffSignalReviewDecision(t *testing.T) {
	d := Decision{Kind: "review", Row: "m"}
	if got := HandoffSignal(d, "feature", "L"); got != "" {
		t.Errorf("a review decision was warned: %q", got)
	}
}

func TestHandoffLine(t *testing.T) {
	want := map[string]string{
		"row risk-big": "likely to hand off to a successor: of the workers in row risk-big, 63% did (35 of 56, measured 2026-12-08, when the row picked opus/xhigh); split the brief into independent parts with their own pull requests, or go on and expect a handoff",
		"feature/L":    "likely to hand off to a successor: of the size L feature workers, 55% did (42 of 76, measured 2026-12-08); split the brief into independent parts with their own pull requests, or go on and expect a handoff",
		"ui/L":         "likely to hand off to a successor: a size L ui worker; of all the workers this warning flags, 50% did (too few size L ui workers for a figure of their own, measured 2026-12-08); split the brief into independent parts with their own pull requests, or go on and expect a handoff",
		"migration/L":  "likely to hand off to a successor: a size L migration worker; of all the workers this warning flags, 50% did (too few size L migration workers for a figure of their own, measured 2026-12-08); split the brief into independent parts with their own pull requests, or go on and expect a handoff",
		"row m":        "likely to hand off to a successor: of the workers in row m, 39% did (28 of 72, measured 2026-12-08); split the brief into independent parts with their own pull requests, or go on and expect a handoff",
	}
	for sig, w := range want {
		if got := HandoffLine(sig); got != w {
			t.Errorf("HandoffLine(%q) =\n%s\nwant\n%s", sig, got, w)
		}
	}
	if got := HandoffLine(""); got != "" {
		t.Errorf("HandoffLine(\"\") = %q, want none", got)
	}
	// A signal this qm does not know (a later qm's, read from the log) still
	// says something true and no figure.
	if got := HandoffLine("release-paperwork-XL"); !strings.Contains(got, "release-paperwork-XL") || strings.Contains(got, "%") {
		t.Errorf("HandoffLine of an unknown signal = %q", got)
	}
}

func TestDecisionHandoffWarningJSON(t *testing.T) {
	d := Decision{Kind: "worker", Row: "m", HandoffWarning: "row m"}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"handoff_warning":"row m"`) {
		t.Errorf("the field is not written: %s", b)
	}
	b, err = json.Marshal(Decision{Kind: "worker", Row: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "handoff_warning") {
		t.Errorf("the field is written with no warning: %s", b)
	}
	// An older record, without the field, reads as no warning.
	var old Record
	if err := json.Unmarshal([]byte(`{"time":"2026-12-01T10:00:00Z","kind":"worker","type":"feature","size":"L","decision":{"kind":"worker","tier":{"model":"opus","effort":"high"},"row":"l"}}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Decision == nil || old.Decision.HandoffWarning != "" {
		t.Errorf("older record read as %+v", old.Decision)
	}
}
