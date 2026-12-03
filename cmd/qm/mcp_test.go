package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPCommand(t *testing.T) {
	routeHermetic(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	qm := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(append([]string{"mcp"}, args...), &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, out, _ := qm("-h"); code != 0 || !strings.Contains(out, "qm mcp add NAME (--url URL | --file FILE | --from-claude SERVER | --connector ADDRESS) [--match TEXT]...") {
		t.Errorf("help: exit %d\n%s", code, out)
	}
	if code, _, errs := qm(); code != 2 || !strings.Contains(errs, "usage:") {
		t.Errorf("no subcommand: exit %d, %q", code, errs)
	}
	if code, out, errs := qm("add", "tracker", "--url", "https://tracker.example.com/mcp", "--match", "tracker", "--match", "issue #"); code != 0 || !strings.Contains(out, "Added tracker") {
		t.Fatalf("add: exit %d\n%s%s", code, out, errs)
	}
	if code, out, _ := qm("list"); code != 0 || !strings.Contains(out, "tracker\n  file: ") || !strings.Contains(out, `match: "tracker", "issue #"`) {
		t.Errorf("list: exit %d\n%s", code, out)
	}
	if code, _, errs := qm("add", "tracker", "--connector", "https://t.example.com/mcp"); code != 1 || !strings.Contains(errs, "in the catalogue already") {
		t.Errorf("add twice: exit %d, %q", code, errs)
	}
	if code, _, errs := qm("add", "--url", "https://x.example.com/mcp"); code != 2 || !strings.Contains(errs, "a NAME is required") {
		t.Errorf("no name: exit %d, %q", code, errs)
	}
	if code, _, errs := qm("add", "x", "--url"); code != 2 {
		t.Errorf("flag without value: exit %d, %q", code, errs)
	}
	if code, _, errs := qm("remove", "tracker", "extra"); code != 2 {
		t.Errorf("remove with two names: exit %d, %q", code, errs)
	}
	if code, out, errs := qm("remove", "tracker"); code != 0 || !strings.Contains(out, "Removed tracker; deleted its file") {
		t.Errorf("remove: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster", "mcp", "tracker.json")); !os.IsNotExist(err) {
		t.Errorf("file left behind: %v", err)
	}
}

// No argument of qm mcp is echoed when it may hold a secret: not by the
// flag parser, not as a stray argument, a name or a subcommand. The real
// command's stderr is checked.
func TestMCPCommandHidesArguments(t *testing.T) {
	routeHermetic(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	const addr = "https://u:pw@example.com/mcp?key=sekrit"
	for _, args := range [][]string{
		{"add", "x", "---url=" + addr},
		{"add", "x", "-=" + addr},
		{"add", "x", "-" + addr},
		{"add", "x", "--url", "https://x.example.com/mcp", addr},
		{"add", addr, "--url", "https://x.example.com/mcp"},
		{"add", "x", "--file", "f.json", "--url=" + addr},
		{"remove", addr},
		{addr},
	} {
		var out, errb bytes.Buffer
		code := run(append([]string{"mcp"}, args...), &out, &errb)
		if code != 2 {
			t.Errorf("%q: exit %d, want 2\n%s", args, code, errb.String())
		}
		for _, s := range []string{"sekrit", "pw@"} {
			if strings.Contains(errb.String()+out.String(), s) {
				t.Errorf("%q: the output shows %q:\n%s%s", args, s, out.String(), errb.String())
			}
		}
	}
}

// A source given by mistake as an address with a token is not repeated in
// the error that refuses it: --from-claude and --file are not usage errors,
// so they have their own path to stderr.
func TestMCPCommandHidesSourceValues(t *testing.T) {
	routeHermetic(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "claude"))
	if err := os.MkdirAll(os.Getenv("CLAUDE_CONFIG_DIR"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json"), []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const addr = "https://u:pw@example.com/mcp?key=sekrit"
	for _, args := range [][]string{
		{"add", "x", "--from-claude", addr},
		{"add", "x", "--file", addr},
		{"add", "x", "--file", "/no/such/key=sekrit.json"},
	} {
		var out, errb bytes.Buffer
		code := run(append([]string{"mcp"}, args...), &out, &errb)
		if code == 0 {
			t.Errorf("%q: exit 0\n%s", args, out.String())
		}
		for _, s := range []string{"sekrit", "pw@"} {
			if strings.Contains(errb.String()+out.String(), s) {
				t.Errorf("%q: the output shows %q:\n%s%s", args, s, out.String(), errb.String())
			}
		}
	}
}

// The help says what the validator takes: an exact address, no wildcard.
func TestMCPHelpSaysExactAddress(t *testing.T) {
	var out, errb bytes.Buffer
	run([]string{"mcp", "-h"}, &out, &errb)
	run([]string{"mcp", "add", "-h"}, &out, &errb)
	s := out.String() + errb.String()
	if strings.Contains(s, "a wildcard in its path") {
		t.Errorf("the help still offers a wildcard:\n%s", s)
	}
	if !strings.Contains(s, "exact address") {
		t.Errorf("the help does not say the address is exact:\n%s", s)
	}
}

// qm mcp: usage errors exit 2, refusals and failures 1.
func TestMCPExitCodes(t *testing.T) {
	cases := []struct {
		name string
		cfg  string
		args []string
		code int
	}{
		{"add without a source", `{}`, []string{"mcp", "add", "tracker"}, 2},
		{"add with two sources", `{}`, []string{"mcp", "add", "x", "--url", "https://a.example.com/mcp", "--connector", "https://a.example.com/mcp"}, 2},
		{"add with a bad name", `{}`, []string{"mcp", "add", "Bad_Name", "--url", "https://a.example.com/mcp"}, 2},
		{"add with a bad address", `{}`, []string{"mcp", "add", "x", "--url", "ftp://a.example.com/mcp"}, 2},
		{"remove of an invalid name", `{}`, []string{"mcp", "remove", "Bad_Name"}, 2},
		{"add of a taken name", `{"mcp":{"x":{"connector":"https://a.example.com/mcp"}}}`, []string{"mcp", "add", "x", "--url", "https://a.example.com/mcp"}, 1},
		{"remove of an unknown name", `{}`, []string{"mcp", "remove", "nope"}, 1},
		{"list of an unparseable config", `{not json`, []string{"mcp", "list"}, 1},
		{"list of an invalid entry", `{"mcp":{"bad":{"match":["text"]}}}`, []string{"mcp", "list"}, 1},
		{"list", `{}`, []string{"mcp", "list"}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
			dir := filepath.Join(home, "config", "quartermaster")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(c.cfg), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errb bytes.Buffer
			if code := run(c.args, &out, &errb); code != c.code {
				t.Errorf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, c.code, out.String(), errb.String())
			}
		})
	}
}
