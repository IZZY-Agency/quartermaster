package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mcpConfig writes a config whose catalogue has tracker and design (the
// testdata files) and, when projectRepo is set, a project_mcp file for it.
func mcpConfig(t *testing.T, projectRepo string) (tracker, design, repoFile string) {
	t.Helper()
	abs := func(rel string) string {
		p, err := filepath.Abs(filepath.Join("testdata", "mcp", rel))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	tracker, design, repoFile = abs("tracker.json"), abs("design.json"), abs("repo.json")
	cfg := map[string]any{"mcp": map[string]any{
		"tracker": map[string]any{"config": tracker, "match": []string{"tracker"}},
		"design":  map[string]any{"config": design, "match": []string{"mock-up"}},
	}}
	if projectRepo != "" {
		// Keyed as qm reads the repository's top level: symlinks resolved
		// (a temporary folder on macOS is under /private).
		top, err := filepath.EvalSymlinks(projectRepo)
		if err != nil {
			t.Fatal(err)
		}
		cfg["project_mcp"] = map[string]string{top: repoFile}
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return tracker, design, repoFile
}

func TestRouteWorkerMCPFlag(t *testing.T) {
	cases := []struct {
		name    string
		brief   string
		args    []string
		project bool
		code    int
		want    string // in the decision's reasons (code 0) or stderr
	}{
		{"none", "Fix a typo.", nil, false, 0, "MCP servers: none"},
		{"one", "Fix a typo.", []string{"--mcp", "tracker"}, false, 0, "MCP servers: tracker"},
		{"several in one value", "Fix a typo.", []string{"--mcp", "tracker,design"}, false, 0, "MCP servers: tracker, design"},
		{"repeated flag", "Fix a typo.", []string{"--mcp", "design", "--mcp", "tracker"}, false, 0, "MCP servers: design, tracker"},
		{"with project_mcp", "Fix a typo.", []string{"--mcp", "tracker"}, true, 0, "MCP servers: project_mcp, tracker"},
		{"project_mcp alone", "Fix a typo.", nil, true, 0, "MCP servers: project_mcp"},
		{"unknown", "Fix a typo.", []string{"--mcp", "nope"}, false, 2, `--mcp "nope" is not in the config's mcp catalogue (qm mcp list); it has design, tracker`},
		{"empty name", "Fix a typo.", []string{"--mcp", "tracker,"}, false, 2, `invalid value "tracker," for flag -mcp: an empty name`},
		{"brief needs it", "Update the Tracker ticket.", nil, false, 1, `The brief mentions "tracker", a pattern of MCP server tracker: add --mcp tracker, or --without-mcp tracker if this worker does not need it.`},
		{"waived", "Update the Tracker ticket.", []string{"--without-mcp", "tracker"}, false, 0, "MCP servers: none"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			routeHermetic(t)
			repo := routeRepo(t)
			projectRepo := ""
			if c.project {
				projectRepo = repo
			}
			mcpConfig(t, projectRepo)
			brief := routeFile(t, t.TempDir(), "brief.md", c.brief+"\n")
			var out, errb bytes.Buffer
			args := append([]string{"route", "worker", "--brief", brief, "--type", "fix", "--size", "S", "--repo", repo, "--json"}, c.args...)
			code := run(args, &out, &errb)
			if code != c.code {
				t.Fatalf("exit %d, want %d; stderr %q", code, c.code, errb.String())
			}
			if c.code != 0 {
				if !strings.Contains(errb.String(), c.want) {
					t.Errorf("stderr %q, want %q", errb.String(), c.want)
				}
				return
			}
			if !strings.Contains(out.String(), c.want) {
				t.Errorf("decision %s, want a reason %q", out.String(), c.want)
			}
		})
	}
}

// qm route worker --repo DIR checks a connector for DIR itself, as qm spawn
// worker --cwd DIR does, not only for the repository's top: a folder's own
// local settings would widen the worker's allowlist there.
func TestRouteWorkerConnectorGuardInFolder(t *testing.T) {
	routeHermetic(t)
	repo := routeRepo(t)
	sub := filepath.Join(repo, "sub")
	local := filepath.Join(sub, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		t.Fatal(err)
	}
	routeFile(t, filepath.Dir(local), "settings.local.json", `{"allowedMcpServers":[{"serverName":"other"}]}`)
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	routeFile(t, dir, "config.json", `{"mcp":{"mail":{"connector":"https://mail.example.com/mcp"}}}`)
	brief := routeFile(t, t.TempDir(), "brief.md", "Fix a typo.\n")
	var out, errb bytes.Buffer
	code := run([]string{"route", "worker", "--brief", brief, "--type", "fix", "--size", "S", "--repo", sub, "--mcp", "mail", "--json"}, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), filepath.Join("sub", ".claude", "settings.local.json")+" sets allowedMcpServers") {
		t.Errorf("exit %d, stderr %q; want the guard naming the folder's local settings", code, errb.String())
	}
}

func TestSpawnWorkerMCPDryRun(t *testing.T) {
	routeHermetic(t)
	t.Setenv("AGTERM_SESSION_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("CLAUDE_PID", "")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
	repo := routeRepo(t)
	tracker, _, repoFile := mcpConfig(t, repo)
	brief := routeFile(t, t.TempDir(), "brief.md", "Close the tracker ticket.\n")
	var out, errb bytes.Buffer
	args := []string{"spawn", "worker", "--brief", brief, "--type", "fix", "--size", "S", "--hint", "sonnet/low", "--name", "w1", "--cwd", repo, "--dry-run"}
	if code := run(args, &out, &errb); code != 1 || !strings.Contains(errb.String(), "--mcp tracker, or --without-mcp tracker") {
		t.Fatalf("exit %d, stderr %q: want the spawn check to refuse", code, errb.String())
	}
	out.Reset()
	errb.Reset()
	if code := run(append(args, "--mcp", "tracker"), &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{
		"; MCP servers: project_mcp, tracker",
		"--strict-mcp-config --mcp-config " + repoFile + " --mcp-config " + tracker + " --settings ",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestSpawnAndRouteHelpNameTheCatalogue(t *testing.T) {
	var out, errb bytes.Buffer
	run([]string{"spawn", "worker", "-h"}, &out, &errb)
	if s := out.String() + errb.String(); !strings.Contains(s, "-mcp") || !strings.Contains(s, "the config's mcp catalogue (qm mcp list)") || !strings.Contains(s, "-without-mcp") {
		t.Errorf("qm spawn worker -h does not say where MCP names come from:\n%s", s)
	}
	out.Reset()
	errb.Reset()
	run([]string{"route", "-h"}, &out, &errb)
	if s := out.String(); !strings.Contains(s, "--mcp NAME[,NAME]") || !strings.Contains(s, "the config's mcp catalogue (qm mcp list)") {
		t.Errorf("qm route -h does not say where MCP names come from:\n%s", s)
	}
}
