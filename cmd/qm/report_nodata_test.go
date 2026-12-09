package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// squeezed is the text of qm report ARGS with runs of spaces cut to one.
func squeezed(t *testing.T, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if code := run(append([]string{"report"}, args...), &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	var lines []string
	for _, l := range strings.Split(out.String(), "\n") {
		lines = append(lines, strings.Join(strings.Fields(l), " "))
	}
	return strings.Join(lines, "\n")
}

// fixture is the content of a file kept under testdata.
func fixture(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// decisionLog is where the test's decision log is.
func decisionLog() string {
	return filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster", "decisions.jsonl")
}

// A Record from before the table pick still loads, and its forced pick is not
// recorded rather than guessed; a newer one is counted in its table row.
func TestReportOverridesFromLog(t *testing.T) {
	hermetic(t)
	put(t, decisionLog(), fixture(t, "../../internal/route/testdata/record-without-table.jsonl")+
		fixture(t, "testdata/report/record-with-table.jsonl"))
	out := squeezed(t)
	for _, want := range []string{"workers: 2,", "worker m 1 1 1 0 opus/high (1)", "not recorded: 1 forced or hint-decided pick(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

// A resume restates the worker's Record. With --since after the original, the
// copy is still no pick.
func TestReportSinceCountsNoCopy(t *testing.T) {
	hermetic(t)
	put(t, decisionLog(), fixture(t, "testdata/report/restated.jsonl"))
	if out := squeezed(t); !strings.Contains(out, "worker m 1 1 1 0 opus/high (1)") {
		t.Errorf("the pick is not counted once:\n%s", out)
	}
	if out := squeezed(t, "--since", "2026-11-21"); strings.Contains(out, "OVERRIDES") {
		t.Errorf("a copy counted as a pick:\n%s", out)
	}
}

// With no reviewer session among the baseline transcripts, nothing says how
// many review rounds there were: no data, not 0.
func TestReportBaselineWithoutReviewersHasNoRounds(t *testing.T) {
	hermetic(t)
	put(t, filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-alpha", "w.jsonl"), fixture(t, "testdata/report/transcript.jsonl"))
	out := squeezed(t, "--baseline", "--before", "2027-01-01")
	for _, want := range []string{"untyped $4.00 1000000 0.0 no data no data", "note: the baseline sessions have no task type"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestReportHelp(t *testing.T) {
	hermetic(t)
	for _, args := range [][]string{{"report", "-h"}, {"report", "--help"}, {"report", "--baseline", "-h"}} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 0 || errb.Len() != 0 {
			t.Errorf("%v: exit %d, stderr %q", args, code, errb.String())
		}
		for _, want := range []string{"usage:\n  qm report", "--before", "--project", "OVERRIDES", "not recorded", "no data"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v: help lacks %q:\n%s", args, want, out.String())
			}
		}
	}
}

// A Record with the handoff warning (#108) is read and counted in its row as
// any other; one without it (an older qm's) is read as before.
func TestReportReadsHandoffWarning(t *testing.T) {
	hermetic(t)
	put(t, decisionLog(), fixture(t, "../../internal/route/testdata/record-without-table.jsonl")+
		fixture(t, "testdata/report/record-with-table.jsonl")+
		fixture(t, "testdata/report/record-with-handoff-warning.jsonl"))
	out := squeezed(t)
	for _, want := range []string{"workers: 3,", "worker m 2 ", "not recorded: 1 forced or hint-decided pick(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}
