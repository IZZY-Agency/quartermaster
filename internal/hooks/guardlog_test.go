package hooks

import (
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// actions lists the action of each guard record of rule, in order.
func actions(t *testing.T, rule string) []string {
	t.Helper()
	var out []string
	for _, r := range records(t, "guard") {
		if r.Rule != rule {
			continue
		}
		if r.Detail != "" {
			t.Errorf("guard record holds text of the session: %+v", r)
		}
		out = append(out, r.Action)
	}
	return out
}

func TestGuardLogsADenial(t *testing.T) {
	cfg := setup(t)
	want(t, fire(t, cfg, "raw-launch-gate", "Bash", bash("codex exec review")), "deny")
	if got := strings.Join(actions(t, "raw-launch-gate"), ","); got != "deny" {
		t.Errorf("actions %q, want deny", got)
	}
}

func TestGuardLogsNotesInNoteMode(t *testing.T) {
	cfg := setup(t)
	cfg.Rules = map[string]string{"read-budget": "note"}
	for i := 0; i < 8; i++ {
		fire(t, cfg, "read-budget", "Grep", grep("x"))
	}
	for i := 0; i < 4; i++ {
		want(t, fire(t, cfg, "read-budget", "Grep", grep("x")), "note")
	}
	if got := strings.Join(actions(t, "read-budget"), ","); got != "note,note,note,note" {
		t.Errorf("actions %q, want four notes and no softening", got)
	}
}

func TestGuardLogsSofteningAndNotesAfter(t *testing.T) {
	cfg := setup(t)
	for i := 0; i < 3; i++ {
		want(t, fire(t, cfg, "raw-launch-gate", "Bash", bash("codex exec review")), "deny")
	}
	for i := 0; i < 2; i++ {
		want(t, fire(t, cfg, "raw-launch-gate", "Bash", bash("codex exec review")), "note")
	}
	if got := strings.Join(actions(t, "raw-launch-gate"), ","); got != "deny,deny,deny,softened,note,note" {
		t.Errorf("actions %q", got)
	}
}

func TestGuardLogsNothingOnPass(t *testing.T) {
	cfg := setup(t)
	want(t, fire(t, cfg, "raw-launch-gate", "Bash", bash("ls")), "pass")
	want(t, fire(t, cfg, "read-budget", "Grep", grep("x")), "pass")
	if recs := records(t, "guard"); len(recs) != 0 {
		t.Errorf("guard records on a pass: %+v", recs)
	}
}

// softenings are the guard records of a softening, without the denials and
// notes logged around them.
func softenings(t *testing.T) []route.Record {
	t.Helper()
	var out []route.Record
	for _, r := range records(t, "guard") {
		if r.Action == "softened" {
			out = append(out, r)
		}
	}
	return out
}
