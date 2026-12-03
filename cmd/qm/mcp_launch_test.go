package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// qm mcp-launch runs the connector guard, then executes claude: a refusal
// exits 1 and starts nothing; a usage error exits 2.
func TestMCPLaunch(t *testing.T) {
	routeHermetic(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	routeFile(t, dir, "config.json", `{"mcp":{"mail":{"connector":"https://mail.example.com/mcp"}}}`)
	repo := routeRepo(t)
	t.Chdir(repo)

	var ran []string
	old := execProgram
	t.Cleanup(func() { execProgram = old })
	execProgram = func(argv []string) error { ran = argv; return nil }

	servers := `[{"name":"mail","connector":"https://mail.example.com/mcp"}]`
	good := []string{"mcp-launch", "--servers", servers, "--", "claude", "--model", "x", "--settings", `{"allowedMcpServers":[{"serverUrl":"https://mail.example.com/mcp"}]}`, "-n", "w"}
	var out, errb bytes.Buffer
	if code := run(good, &out, &errb); code != 0 || len(ran) == 0 || ran[0] != "claude" {
		t.Fatalf("exit %d, ran %q, stderr %q; want claude started", code, ran, errb.String())
	}

	ran = nil
	errb.Reset()
	local := filepath.Join(repo, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		t.Fatal(err)
	}
	routeFile(t, filepath.Dir(local), "settings.local.json", `{"allowedMcpServers":[{"serverName":"other"}]}`)
	if code := run(good, &out, &errb); code != 1 || ran != nil || !strings.Contains(errb.String(), "connector refused at launch") {
		t.Errorf("exit %d, ran %q, stderr %q; want the launch refused", code, ran, errb.String())
	}

	for _, args := range [][]string{
		{"mcp-launch", "--", "claude"},
		{"mcp-launch", "--servers", "not json", "--", "claude"},
		{"mcp-launch", "--servers", servers},
	} {
		errb.Reset()
		if code := run(args, &out, &errb); code != 2 || ran != nil {
			t.Errorf("%q: exit %d, ran %q; want a usage error", args, code, ran)
		}
	}
}

// The guard loads the config file the spawn read (--config), not the one
// of the environment the terminal starts the line in (round 4, finding 4).
func TestMCPLaunchReadsTheSpawnsConfigFile(t *testing.T) {
	routeHermetic(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	// The spawn's config holds the connector; the environment of the launch
	// has another, empty one.
	spawnDir := t.TempDir()
	routeFile(t, spawnDir, "config.json", `{"mcp":{"mail":{"connector":"https://mail.example.com/mcp"}}}`)
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	routeFile(t, dir, "config.json", `{}`)
	t.Chdir(routeRepo(t))

	var ran []string
	old := execProgram
	t.Cleanup(func() { execProgram = old })
	execProgram = func(argv []string) error { ran = argv; return nil }

	servers := `[{"name":"mail","connector":"https://mail.example.com/mcp"}]`
	claude := []string{"claude", "--model", "x", "--settings", `{"allowedMcpServers":[{"serverUrl":"https://mail.example.com/mcp"}]}`, "-n", "w"}
	var out, errb bytes.Buffer
	args := append([]string{"mcp-launch", "--servers", servers}, "--")
	if code := run(append(args, claude...), &out, &errb); code != 1 || ran != nil {
		t.Fatalf("without --config: exit %d, ran %q; want the other catalogue to refuse it", code, ran)
	}
	errb.Reset()
	withConfig := append([]string{"mcp-launch", "--servers", servers, "--config", filepath.Join(spawnDir, "config.json"), "--"}, claude...)
	if code := run(withConfig, &out, &errb); code != 0 || len(ran) == 0 {
		t.Errorf("with --config: exit %d, ran %q, stderr %q; want claude started", code, ran, errb.String())
	}
	errb.Reset()
	ran = nil
	missing := append([]string{"mcp-launch", "--servers", servers, "--config", filepath.Join(spawnDir, "none.json"), "--"}, claude...)
	if code := run(missing, &out, &errb); code != 1 || ran != nil {
		t.Errorf("a missing --config file: exit %d, ran %q; want a refusal (no catalogue is no leave)", code, ran)
	}
}
