package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// handoffConfig writes a config whose worker.handoff_warning is on.
func handoffConfig(t *testing.T, on bool) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	routeFile(t, dir, "config.json", `{"worker":{"handoff_warning":`+map[bool]string{true: "true", false: "false"}[on]+`}}`)
}

const featureLLine = "likely to hand off to a successor: of the size L feature workers, 55% did (42 of 76, measured 2026-12-08); split the brief into independent parts with their own pull requests, or go on and expect a handoff"

func TestRouteWorkerHandoffWarning(t *testing.T) {
	routeHermetic(t)
	brief := routeFile(t, t.TempDir(), "brief.md", "Add a new command.\n")
	args := []string{"route", "worker", "--brief", brief, "--type", "feature", "--size", "L", "--repo", t.TempDir()}
	var out, errOut bytes.Buffer
	if code := run(args, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if want := "qm route: warning: " + featureLLine + "\n"; errOut.String() != want {
		t.Errorf("stderr %q, want %q", errOut.String(), want)
	}
	if !strings.Contains(out.String(), " (row l): ") || strings.Count(out.String(), "\n") != 2 || !strings.Contains(out.String(), "\nquiet: ") {
		t.Errorf("stdout %q: the decision line and the kind line alone", out.String())
	}

	// --json: a field; stdout stays one JSON document.
	out.Reset()
	errOut.Reset()
	if code := run(append(args, "--json"), &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	var d route.Decision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
	}
	if d.HandoffWarning != "feature/L" {
		t.Errorf("handoff_warning %q, want feature/L", d.HandoffWarning)
	}
	if want := "qm route: warning: " + featureLLine + "\n"; errOut.String() != want {
		t.Errorf("stderr %q, want %q", errOut.String(), want)
	}

	// Switched off: nothing said, no field.
	handoffConfig(t, false)
	out.Reset()
	errOut.Reset()
	if code := run(append(args, "--json"), &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if errOut.Len() != 0 || strings.Contains(out.String(), "handoff_warning") {
		t.Errorf("switched off, stderr %q, stdout %s", errOut.String(), out.String())
	}
}

func TestRouteWorkerNoHandoffWarning(t *testing.T) {
	routeHermetic(t)
	brief := routeFile(t, t.TempDir(), "brief.md", "Add a new command.\n")
	var out, errOut bytes.Buffer
	if code := run([]string{"route", "worker", "--brief", brief, "--type", "feature", "--size", "S", "--repo", t.TempDir(), "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if errOut.Len() != 0 || strings.Contains(out.String(), "handoff_warning") {
		t.Errorf("warned: stderr %q, stdout %s", errOut.String(), out.String())
	}
}

func TestSpawnWorkerDryRunHandoffWarning(t *testing.T) {
	for _, on := range []bool{true, false} {
		routeHermetic(t)
		t.Setenv("QM_PROJECT_ID", "")
		t.Setenv("QM_WORKSPACE", "")
		t.Setenv("AGTERM_SESSION_ID", "")
		t.Setenv("TMUX", "")
		t.Setenv("CLAUDE_PID", "")
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
		t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
		handoffConfig(t, on)
		repo := routeRepo(t)
		brief := routeFile(t, t.TempDir(), "brief.md", "Add a new command.\n")
		var out, errb bytes.Buffer
		code := run([]string{"spawn", "worker", "--brief", brief, "--type", "feature", "--size", "L", "--hint", "sonnet/high", "--name", "w1", "--cwd", repo, "--dry-run"}, &out, &errb)
		if code != 0 {
			t.Fatalf("exit %d, stderr %q", code, errb.String())
		}
		warned := strings.Contains(errb.String(), "qm spawn: warning: "+featureLLine+"\n")
		if warned != on {
			t.Errorf("switch %v: stderr %q", on, errb.String())
		}
		if strings.Contains(out.String(), "likely to hand off") {
			t.Errorf("the warning went to stdout:\n%s", out.String())
		}
	}
}
