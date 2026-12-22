package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// putSession writes the transcript of session id in the project folder.
func putSession(t *testing.T, folder, id string, lines ...string) {
	t.Helper()
	put(t, filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", folder, id+".jsonl"), strings.Join(lines, "\n")+"\n")
}

// putLog writes the decision log.
func putLog(t *testing.T, lines ...string) {
	t.Helper()
	put(t, filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster", "decisions.jsonl"), strings.Join(lines, "\n")+"\n")
}

func reportOut(t *testing.T, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if code := run(append([]string{"report"}, args...), &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	return out.String()
}

// baselineRow is the written baseline's row of typ, with single spaces.
func baselineRow(out, typ string) string {
	head, _, _ := strings.Cut(out, "\nTIER")
	for _, l := range strings.Split(head, "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == typ {
			return strings.Join(f, " ")
		}
	}
	return ""
}

// The sessions of the fixtures: ids of the form Claude Code gives.
const (
	wA      = "0a0a0a0a-1111-4222-8333-444444444444"
	wB      = "0b0b0b0b-1111-4222-8333-444444444444"
	coordID = "0c0c0c0c-1111-4222-8333-444444444444"
	spawnID = "0d0d0d0d-1111-4222-8333-444444444444"
)

// The records are shaped as qm writes them: reviewOfA as qm spawn review does.
const (
	workerBrief = `{"type":"user","timestamp":"2026-01-01T00:00:00Z","cwd":"/r","message":{"content":"You are a worker"}}`
	openedPR    = `{"type":"assistant","timestamp":"2026-01-01T00:01:00Z","message":{"id":"m","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"gh pr create --fill"}}],"usage":{"input_tokens":1000000}}}
{"type":"user","timestamp":"2026-01-01T00:02:00Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"https://github.com/o/r/pull/7"}]}}`
	workerOfA = `{"time":"2026-01-01T00:00:00Z","kind":"worker","project":"/r","branch":"feat","name":"a","claude_session":"` + wA + `","type":"fix","decision":{"kind":"worker","tier":{"model":"opus","effort":"high"}}}`
	reviewOfA = `{"time":"2026-01-01T02:05:00Z","kind":"review","project":"/r","branch":"feat","session":"` + coordID + `","pr_url":"https://github.com/o/r/pull/7","started":"2026-01-01T02:00:00.5Z","name":"20260101-020000-abcdef","round":1,"detail":"{\"verdict\":\"mergeable-after-fixes\",\"p1\":1,\"p2\":1,\"p3\":0}"}`
)

// The baseline's P1+P2 links a review by its branch, as the report does.
func TestReportBaselineLinksByBranch(t *testing.T) {
	hermetic(t)
	t.Setenv("PATH", t.TempDir()) // no gh: the pull request is not described
	putSession(t, "-alpha", wA, workerBrief, openedPR)
	putLog(t, workerOfA, reviewOfA)
	if row := baselineRow(reportOut(t, "--baseline", "--before", "2026-02-01"), "fix"); !strings.HasSuffix(row, " 2.0") {
		t.Errorf("row = %q, want a median P1+P2 of 2.0", row)
	}
}

// The pull request on a review ties it to no worker, also to the one
// whose transcript shows the gh pr create that opened it: here the worker was
// on main and the review on feat.
func TestReportPullRequestTiesNoReview(t *testing.T) {
	hermetic(t)
	t.Setenv("PATH", t.TempDir()) // no gh
	putSession(t, "-alpha", wA, workerBrief, openedPR)
	putLog(t, strings.Replace(workerOfA, `"branch":"feat"`, `"branch":"main"`, 1), reviewOfA)
	if out := reportOut(t); !strings.Contains(out, "reviews of the period: 0 linked to a worker above, 1 not linked") {
		t.Errorf("want the review with no one:\n%s", out)
	}
}

// A guard Record a worker wrote does not make it a coordinator; the session qm
// up adopted as one, and the one that spawned the worker, stay out.
func TestReportBaselineKeepsWorkerThatLogged(t *testing.T) {
	hermetic(t)
	t.Setenv("PATH", t.TempDir()) // no gh
	for _, id := range []string{wA, coordID, spawnID} {
		putSession(t, "-alpha", id, workerBrief, openedPR)
	}
	putLog(t, strings.Replace(workerOfA, `"name":"a",`, `"name":"a","session":"`+spawnID+`",`, 1),
		`{"time":"2026-01-01T01:00:00Z","kind":"guard","rule":"read-budget","action":"denied","session":"`+wA+`"}`,
		`{"time":"2026-01-01T02:00:00Z","kind":"up","action":"adopt","project":"/r","up_project":"p","claude_session":"`+coordID+`","name":"r","detail":"coordinator"}`)
	// The worker alone has a type; a coordinator would be untyped.
	out := reportOut(t, "--baseline", "--before", "2026-02-01")
	if !strings.Contains(out, "baseline: 1 worker sessions") || baselineRow(out, "fix") == "" || baselineRow(out, "untyped") != "" {
		t.Errorf("want the worker in the baseline and the coordinators out:\n%s", out)
	}
}

// With --project, the P1+P2 median takes the workers of those projects only.
func TestReportBaselineFindingsOfTheProjectsOnly(t *testing.T) {
	hermetic(t)
	t.Setenv("PATH", t.TempDir())
	putSession(t, "-alpha", wA, workerBrief, openedPR)
	putSession(t, "-beta", wB, workerBrief)
	putLog(t, workerOfA, reviewOfA,
		`{"time":"2026-01-01T00:00:00Z","kind":"worker","project":"/s","branch":"feat","name":"b","claude_session":"`+wB+`","type":"fix","decision":{"kind":"worker","tier":{"model":"opus","effort":"high"}}}`,
		// A record of an older version: no session, pull request or start,
		// so the branch places it.
		`{"time":"2026-01-01T03:00:00Z","kind":"review","project":"/s","branch":"feat","name":"20260101-020000-bbbbbb","round":1,"detail":"{\"verdict\":\"not-mergeable\",\"p1\":8,\"p2\":0,\"p3\":0}"}`)
	for project, want := range map[string]string{"": " 5.0", "alpha": " 2.0", "beta": " 8.0"} {
		args := []string{"--baseline", "--before", "2026-02-01"}
		if project != "" {
			args = append(args, "--project", project)
		}
		if row := baselineRow(reportOut(t, args...), "fix"); !strings.HasSuffix(row, want) {
			t.Errorf("--project %q: row = %q, want a median P1+P2 of%s", project, row, want)
		}
	}
}
