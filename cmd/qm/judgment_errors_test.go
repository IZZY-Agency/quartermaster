package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// failingGate turns Jev on and makes the privacy helper fail, quoting quoted.
func failingGate(t *testing.T, quoted string) {
	t.Helper()
	fixture, err := filepath.Abs("testdata/jev-worker-plain.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("QM_FAKE_JEV", fixture)
	helper := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\necho '"+quoted+"' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QM_PRIVCHECK", helper)
}

// The person who runs the command reads the gate's full error on stderr; the
// decision it prints, which is what a record holds, has the fixed words only.
func TestJudgmentErrorGoesToStderrOnly(t *testing.T) {
	const quoted = "quoted-brief-text"
	check := func(t *testing.T, code int, stdout, stderr string) {
		t.Helper()
		if code != 0 {
			t.Fatalf("exit %d, stderr %q", code, stderr)
		}
		if strings.Contains(stdout, quoted) || !strings.Contains(stdout, "the privacy gate failed") {
			t.Errorf("stdout must give the fixed reason only:\n%s", stdout)
		}
		if !strings.Contains(stderr, "privacy gate: ") || !strings.Contains(stderr, quoted) {
			t.Errorf("stderr lacks the error: %q", stderr)
		}
		for _, r := range routeLogged(t) {
			b, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), quoted) {
				t.Errorf("the record carries the error: %s", b)
			}
		}
	}
	runIn := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(args, &out, &errb)
		return code, out.String(), errb.String()
	}
	brief := func(t *testing.T) string {
		return routeFile(t, t.TempDir(), "brief.md", "Fix the typo in the readme.\n")
	}
	for _, typ := range []string{"docs", "review"} {
		t.Run("route worker "+typ, func(t *testing.T) {
			routeHermetic(t)
			failingGate(t, quoted)
			repo := routeRepo(t)
			code, out, errb := runIn("route", "worker", "--brief", brief(t), "--type", typ, "--size", "S", "--repo", repo)
			check(t, code, out, errb)
			code, out, errb = runIn("route", "worker", "--brief", brief(t), "--type", typ, "--size", "S", "--repo", repo, "--json")
			if code != 0 || strings.Contains(out, quoted) || !strings.Contains(errb, quoted) {
				t.Errorf("--json: exit %d, stdout %q, stderr %q", code, out, errb)
			}
		})
	}
	t.Run("route review", func(t *testing.T) {
		routeHermetic(t)
		failingGate(t, quoted)
		code, out, errb := runIn("route", "review", "--prompt", brief(t), "--base", "main", "--repo", routeRepo(t))
		check(t, code, out, errb)
	})
	t.Run("spawn review", func(t *testing.T) {
		spawnHermetic(t, oneP1)
		failingGate(t, quoted)
		code, out, errb := spawnRun(t, "--prompt", brief(t), "--base", "main", "--repo", routeRepo(t), "--wait")
		check(t, code, out, errb)
		if n := len(routeLogged(t)); n != 1 {
			t.Errorf("%d records, want the review's", n)
		}
	})
	t.Run("spawn worker", func(t *testing.T) {
		routeHermetic(t)
		failingGate(t, quoted)
		t.Setenv("AGTERM_SESSION_ID", "")
		t.Setenv("TMUX", "")
		t.Setenv("CLAUDE_PID", "")
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
		t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
		repo := routeRepo(t)
		code, out, errb := runIn("spawn", "worker", "--brief", brief(t), "--type", "docs", "--size", "S", "--hint", "sonnet/low", "--name", "n", "--cwd", repo, "--dry-run")
		check(t, code, out, errb)
	})
}

// A Codex state that cannot be read is a fixed reason too, with the error on
// stderr.
func TestCodexUsageErrorGoesToStderrOnly(t *testing.T) {
	const said = "there is no home folder" // of limits' error without one
	routeHermetic(t)
	codexLook = func(string) (string, error) { return "codex", nil }
	repo := routeRepo(t)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check the notes file.\n")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("HOME", "")
	var out, errb bytes.Buffer
	code := run([]string{"route", "review", "--prompt", prompt, "--base", "main", "--repo", repo}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if strings.Contains(out.String(), said) || !strings.Contains(out.String(), "Codex off (Codex usage unreadable)") {
		t.Errorf("stdout: %s", out.String())
	}
	if !strings.Contains(errb.String(), said) {
		t.Errorf("stderr: %s", errb.String())
	}
}
