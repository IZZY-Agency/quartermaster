package outcomes

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

func guard(session, rule, action string) route.Record {
	return route.Record{Kind: "guard", Session: session, Rule: rule, Action: action}
}

func TestGuardCounts(t *testing.T) {
	recs := []route.Record{
		guard("s1", "read-budget", "deny"),
		guard("s1", "read-budget", "deny"),
		guard("s1", "read-budget", "deny"),
		guard("s1", "read-budget", "softened"),
		guard("s1", "read-budget", "note"),
		guard("s2", "read-budget", "note"),
		guard("s2", "write-note", "stop-allowed"),
	}
	rep := Build(input(recs, nil))
	want := []GuardCount{
		{Rule: "read-budget", Denials: 3, Notes: 2, Softenings: 1, Sessions: 2, Fired: true, Recorded: true},
		{Rule: "raw-launch-gate"},
	}
	if len(rep.Guards) != len(want) {
		t.Fatalf("guards = %+v", rep.Guards)
	}
	for i := range want {
		if rep.Guards[i] != want[i] {
			t.Errorf("guard %d = %+v, want %+v", i, rep.Guards[i], want[i])
		}
	}
	var b bytes.Buffer
	rep.Write(&b)
	out := regexp.MustCompile(` +`).ReplaceAllString(b.String(), " ")
	for _, s := range []string{
		"GUARD COUNTS",
		"RULE DENIALS NOTES SOFTENINGS SESSIONS",
		"read-budget 3 2 1 2",
		"raw-launch-gate no data no data no data no data",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, b.String())
		}
	}
}

// Records written before every denial and note was logged hold only the
// softening: the denials and notes behind it are unknown, not 0.
func TestGuardCountsOnlySoftened(t *testing.T) {
	rep := Build(input([]route.Record{guard("s1", "read-budget", "softened"), guard("s2", "read-budget", "softened")}, nil))
	if g := rep.Guards[0]; g != (GuardCount{Rule: "read-budget", Softenings: 2, Sessions: 2, Recorded: true, Unlogged: 2}) {
		t.Fatalf("guard = %+v", g)
	}
	var b bytes.Buffer
	rep.Write(&b)
	out := regexp.MustCompile(` +`).ReplaceAllString(b.String(), " ")
	if !strings.Contains(out, "read-budget no data no data 2 2") {
		t.Errorf("output:\n%s", b.String())
	}
}

// Days that mix softenings from before denials were logged with new records:
// a softening follows three logged denials of its rule in its session, so one
// without them predates the logging, and the denials and notes are a lower
// bound.
func TestGuardCountsMixed(t *testing.T) {
	recs := []route.Record{
		guard("old", "read-budget", "softened"),
		guard("old", "read-budget", "softened"),
		guard("s1", "read-budget", "deny"),
		guard("s1", "read-budget", "deny"),
		guard("s1", "read-budget", "deny"),
		guard("s1", "read-budget", "softened"),
		guard("s1", "read-budget", "note"),
		guard("s2", "read-budget", "deny"),
		guard("s2", "read-budget", "softened"),
		guard("s3", "raw-launch-gate", "deny"),
	}
	rep := Build(input(recs, nil))
	if g := rep.Guards[0]; g.Unlogged != 2+1 {
		t.Errorf("read-budget unlogged = %d, want 3", g.Unlogged)
	}
	if g := rep.Guards[1]; g.Unlogged != 0 {
		t.Errorf("raw-launch-gate unlogged = %d", g.Unlogged)
	}
	var b bytes.Buffer
	rep.Write(&b)
	out := regexp.MustCompile(` +`).ReplaceAllString(b.String(), " ")
	if !strings.Contains(out, "read-budget 4 1 4 3") {
		t.Errorf("table:\n%s", b.String())
	}
	line := "read-budget: 3 of 4 softenings predate the logging of denials and notes: its denials and notes are a lower bound for these days"
	if !strings.Contains(b.String(), line) {
		t.Errorf("output lacks %q:\n%s", line, b.String())
	}
	if strings.Contains(b.String(), "raw-launch-gate: ") {
		t.Errorf("a line for a rule with every softening logged:\n%s", b.String())
	}
}
