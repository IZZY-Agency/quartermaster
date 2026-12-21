package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func modelsConfig(t *testing.T, json string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	routeFile(t, dir, "config.json", json)
}

func modelsSpawnDry(t *testing.T) (code int, out, errOut string) {
	t.Helper()
	t.Setenv("AGTERM_SESSION_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("CLAUDE_PID", "")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
	repo := routeRepo(t)
	brief := routeFile(t, t.TempDir(), "brief.md", "Fix the typo in the readme.\n")
	var o, e bytes.Buffer
	code = run([]string{"spawn", "worker", "--brief", brief, "--type", "docs", "--size", "S", "--hint", "sonnet/low", "--name", "w1", "--cwd", repo, "--dry-run"}, &o, &e)
	return code, o.String(), e.String()
}

// A worker gets the routing name unless the config pins it to a model id;
// the decision says so.
func TestSpawnWorkerModelPinnedByTheConfig(t *testing.T) {
	routeHermetic(t)
	modelsConfig(t, `{"models":{"sonnet":"claude-sonnet-5-5"}}`)
	code, out, errOut := modelsSpawnDry(t)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{"--model claude-sonnet-5-5 --effort low", "model sonnet pinned to claude-sonnet-5-5 (the config's models)"} {
		if !strings.Contains(out+errOut, want) {
			t.Errorf("output lacks %q:\n%s\n%s", want, out, errOut)
		}
	}
}

// A models that is wrong starts nothing: a pin dropped silently would start
// the worker on another model.
func TestSpawnWorkerRefusesWrongModels(t *testing.T) {
	routeHermetic(t)
	modelsConfig(t, `{"models":{"sonnet":"--effort"}}`)
	code, out, errOut := modelsSpawnDry(t)
	if code == 0 || !strings.Contains(errOut, `models.sonnet is "--effort"`) || strings.Contains(out, "#!/bin/sh") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestStatusModels(t *testing.T) {
	statusHermetic(t)
	wantIn(t, statusOut(t), "Models:\n  workers and Claude reviewers: fable, haiku, opus, sonnet (")
	modelsConfig(t, `{"models":{"opus":"claude-opus-5-5"}}`)
	wantIn(t, statusOut(t), "workers and Claude reviewers: fable, haiku, opus pinned to claude-opus-5-5, sonnet (")
	wantIn(t, statusOut(t, "--json"), `"opus": "claude-opus-5-5"`, `"sonnet": "sonnet"`)
	modelsConfig(t, `{"models":{"gpt":"x"}}`)
	wantIn(t, statusOut(t), `not usable, so no worker or review starts: models has "gpt"`)
	// A value that is no model id is shown only inside the quoted error.
	modelsConfig(t, `{"models":{"opus":"x\nRules:"}}`)
	out := statusOut(t)
	wantIn(t, out, "workers and Claude reviewers: fable, haiku, opus, sonnet (", `models.opus is "x\nRules:"`)
	if strings.Count(out, "Rules:\n") != 1 || strings.Contains(out, "pinned to") {
		t.Errorf("status shows the unusable value:\n%s", out)
	}
}

// The review job carries the pins of the config that was checked when it was
// queued: the runner reads no config for them.
func TestSpawnReviewJobCarriesThePins(t *testing.T) {
	routeHermetic(t)
	modelsConfig(t, `{"models":{"sonnet":"claude-sonnet-5-5"}}`)
	rd, err := routeDeps()
	if err != nil || rd.models["sonnet"] != "claude-sonnet-5-5" {
		t.Fatalf("routeDeps models = %v, %v", rd.models, err)
	}
	modelsConfig(t, `{"models":{"sonnet":"--"}}`)
	if _, err := routeDeps(); err == nil {
		t.Error("a wrong models was accepted")
	}
}
