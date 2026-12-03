package setup

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A usage error (a bad name, no source or two) is ErrUsage, which qm mcp
// maps to exit 2; a refusal on the config's state is not.
func TestMCPUsageErrors(t *testing.T) {
	cfg := mcpIsolate(t)
	writeCfg(t, cfg, `{"mcp":{"taken":{"connector":"https://t.example.com/mcp"}}}`)
	for _, r := range []MCPAddRequest{
		{Name: "My Tracker", URL: "https://a.example.com/mcp"},
		{Name: "x"},
		{Name: "x", URL: "https://a.example.com/mcp", Connector: "https://a.example.com/mcp"},
		{Name: "x", URL: "ftp://a.example.com/mcp"},
		{Name: "x", Connector: "https://*/mcp"},
		{Name: "x", URL: "https://a.example.com/mcp", Match: []string{"ab"}},
	} {
		if err := MCPAdd(r, &bytes.Buffer{}); !errors.Is(err, ErrUsage) {
			t.Errorf("%+v: error %v, want ErrUsage", r, err)
		}
	}
	if err := MCPAdd(MCPAddRequest{Name: "taken", URL: "https://a.example.com/mcp"}, &bytes.Buffer{}); err == nil || errors.Is(err, ErrUsage) {
		t.Errorf("taken: %v, want a refusal that is not a usage error", err)
	}
	if err := MCPRemove("Not A Name", &bytes.Buffer{}); !errors.Is(err, ErrUsage) {
		t.Errorf("remove of an invalid name not in the catalogue: %v, want ErrUsage", err)
	}
}

// qm mcp remove deletes only a regular file at exactly the path qm derives
// from a valid name, and no other entry or project_mcp file uses.
func TestMCPRemoveDeletesOnlyItsOwnFile(t *testing.T) {
	t.Run("invalid name from a hand-edited config", func(t *testing.T) {
		cfg := mcpIsolate(t)
		outside := filepath.Join(filepath.Dir(cfg), "evil.json")
		writeCfg(t, outside, `{}`)
		writeCfg(t, cfg, `{"mcp":{"../evil":{"config":"`+outside+`"}}}`)
		var out bytes.Buffer
		if err := MCPRemove("../evil", &out); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(outside); err != nil {
			t.Errorf("a file outside qm's folder was deleted: %v", err)
		}
		if entry(t, cfg, "../evil") != nil {
			t.Error("the entry is still there")
		}
	})
	t.Run("a link in place of the file", func(t *testing.T) {
		cfg := mcpIsolate(t)
		if err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		own := filepath.Join(qmDir(t), "tracker.json")
		target := filepath.Join(t.TempDir(), "mine.json")
		writeCfg(t, target, `{}`)
		if err := os.Remove(own); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, own); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := MCPRemove("tracker", &out); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(own); err != nil {
			t.Errorf("the link was deleted: %v", err)
		}
		if _, err := os.Stat(target); err != nil {
			t.Errorf("the link's target was deleted: %v", err)
		}
		if entry(t, cfg, "tracker") != nil || !strings.Contains(out.String(), "kept") {
			t.Errorf("entry %v, output:\n%s", entry(t, cfg, "tracker"), out.String())
		}
	})
	t.Run("a file another entry uses", func(t *testing.T) {
		cfg := mcpIsolate(t)
		if err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		own := filepath.Join(qmDir(t), "tracker.json")
		writeCfg(t, cfg, `{"mcp":{"tracker":{"config":"`+own+`"},"copy":{"config":"`+own+`"}},"project_mcp":{}}`)
		if err := MCPRemove("tracker", &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(own); err != nil {
			t.Errorf("a file the entry copy uses was deleted: %v", err)
		}
		writeCfg(t, cfg, `{"mcp":{"tracker":{"config":"`+own+`"}},"project_mcp":{"/work/repo":"`+own+`"}}`)
		if err := MCPRemove("tracker", &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(own); err != nil {
			t.Errorf("a project_mcp file was deleted: %v", err)
		}
	})
}

// A hand-edited entry that is not an object is removed, without a panic and
// without deleting a file.
func TestMCPRemoveMalformedEntry(t *testing.T) {
	for _, v := range []string{`null`, `"text"`, `["a"]`, `{"config":7}`} {
		t.Run(v, func(t *testing.T) {
			cfg := mcpIsolate(t)
			own := filepath.Join(qmDir(t), "bad.json")
			writeCfg(t, own, `{}`)
			writeCfg(t, cfg, `{"mcp":{"bad":`+v+`,"keep":{"connector":"https://k.example.com/mcp"}}}`)
			if err := MCPRemove("bad", &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			cat := readCfgMap(t, cfg)["mcp"].(map[string]any)
			if _, ok := cat["bad"]; ok || cat["keep"] == nil {
				t.Errorf("catalogue = %v", cat)
			}
			if _, err := os.Stat(own); err != nil {
				t.Errorf("the file of a malformed entry was deleted: %v", err)
			}
		})
	}
}

// The file goes first: when it cannot be deleted, the entry stays, so a
// retry finishes the job.
func TestMCPRemoveRetryAfterFailedDelete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	cfg := mcpIsolate(t)
	if err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(qmDir(t), "tracker.json")
	if err := os.Chmod(qmDir(t), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(qmDir(t), 0o700) })
	if err := MCPRemove("tracker", &bytes.Buffer{}); err == nil {
		t.Fatal("remove succeeded with a folder it cannot write")
	}
	if entry(t, cfg, "tracker") == nil {
		t.Fatal("the entry went although its file stayed")
	}
	if err := os.Chmod(qmDir(t), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := MCPRemove("tracker", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(own); !os.IsNotExist(err) || entry(t, cfg, "tracker") != nil {
		t.Errorf("after the retry: file %v, entry %v", err, entry(t, cfg, "tracker"))
	}
}

// qm mcp add creates its file exclusively, in a real folder, and rolls back
// only the file it made.
func TestMCPAddCreatesExclusively(t *testing.T) {
	t.Run("a leftover file", func(t *testing.T) {
		cfg := mcpIsolate(t)
		writeCfg(t, cfg, `{}`)
		own := filepath.Join(qmDir(t), "tracker.json")
		writeCfg(t, own, `leftover`)
		err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "exists") {
			t.Fatalf("error = %v, want a refusal saying the file exists", err)
		}
		if b, _ := os.ReadFile(own); string(b) != "leftover" {
			t.Errorf("the leftover was overwritten: %q", b)
		}
		if entry(t, cfg, "tracker") != nil {
			t.Error("the entry was added")
		}
	})
	t.Run("a linked folder", func(t *testing.T) {
		cfg := mcpIsolate(t)
		writeCfg(t, cfg, `{}`)
		target := t.TempDir()
		if err := os.Chmod(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, qmDir(t)); err != nil {
			t.Fatal(err)
		}
		err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "not a folder") {
			t.Fatalf("error = %v, want a refusal of the linked folder", err)
		}
		if mode(t, target) != 0o755 {
			t.Errorf("the link's target changed mode: %v", mode(t, target))
		}
		if _, err := os.Stat(filepath.Join(target, "tracker.json")); !os.IsNotExist(err) {
			t.Errorf("a file was written through the link: %v", err)
		}
	})
	t.Run("a file in place of the folder", func(t *testing.T) {
		cfg := mcpIsolate(t)
		writeCfg(t, cfg, `{}`)
		writeCfg(t, qmDir(t), `x`)
		if err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "not a folder") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("rollback of only its own file", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores folder permissions")
		}
		cfg := mcpIsolate(t)
		writeCfg(t, cfg, `{}`)
		if err := MCPAdd(MCPAddRequest{Name: "first", URL: "https://first.example.com/mcp"}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(cfg)
		if err := os.Chmod(dir, 0o500); err != nil { // the backup cannot be written
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if err := MCPAdd(MCPAddRequest{Name: "second", URL: "https://second.example.com/mcp"}, &bytes.Buffer{}); err == nil {
			t.Fatal("add succeeded without a backup")
		}
		if _, err := os.Stat(filepath.Join(qmDir(t), "second.json")); !os.IsNotExist(err) {
			t.Errorf("the failed add left its file: %v", err)
		}
		if _, err := os.Stat(filepath.Join(qmDir(t), "first.json")); err != nil {
			t.Errorf("the rollback deleted another entry's file: %v", err)
		}
	})
}

// Adds at the same time all land: the read, change and write of the config
// are one locked step, and each backup has its own name.
func TestMCPAddConcurrent(t *testing.T) {
	cfg := mcpIsolate(t)
	writeCfg(t, cfg, `{}`)
	old := backupStamp
	backupStamp = func() int64 { return 1_800_000_000 }
	t.Cleanup(func() { backupStamp = old })
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			errs[i] = MCPAdd(MCPAddRequest{Name: fmt.Sprintf("s%d", i), URL: fmt.Sprintf("https://s%d.example.com/mcp", i)}, &bytes.Buffer{})
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("s%d: %v", i, err)
		}
	}
	cat := readCfgMap(t, cfg)["mcp"].(map[string]any)
	if len(cat) != n {
		t.Errorf("catalogue has %d entries, want %d: %v", len(cat), n, cat)
	}
	if b, _ := filepath.Glob(cfg + ".qm-backup-*"); len(b) != n {
		t.Errorf("backups = %d, want %d", len(b), n)
	}
}

// No address is printed with its user or query part: not in the list, the
// add message, the login note or an error.
func TestMCPAddressesRedacted(t *testing.T) {
	hidden := []string{"sekrit", "pw@", "frag"}
	check := func(t *testing.T, what, s string) {
		t.Helper()
		for _, h := range hidden {
			if strings.Contains(s, h) {
				t.Errorf("%s shows %q:\n%s", what, h, s)
			}
		}
	}
	cfg := mcpIsolate(t)
	addr := "https://u:pw@example.com/mcp?key=sekrit#frag"
	claude := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")
	writeCfg(t, claude, `{"mcpServers":{"tracker":{"type":"http","url":"`+addr+`"}}}`)
	var out bytes.Buffer
	if err := MCPAdd(MCPAddRequest{Name: "tk", URL: addr}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "https://example.com/mcp?… as server tracker") {
		t.Errorf("the login note does not name the address without its secret parts:\n%s", out.String())
	}
	check(t, "add", out.String())
	// Whether the config's rules take a connector with a query or not, the
	// address is never shown with it.
	out.Reset()
	err := MCPAdd(MCPAddRequest{Name: "mail", Connector: "https://mail.example.com/mcp?token=sekrit"}, &out)
	if err != nil {
		check(t, "add connector error", err.Error())
	}
	check(t, "add connector", out.String())
	writeCfg(t, cfg, `{"mcp":{"mail":{"connector":"https://mail.example.com/mcp?token=sekrit"}}}`)
	out.Reset()
	_ = MCPList(&out)
	if !strings.Contains(out.String(), "connector: https://mail.example.com/mcp?…") {
		t.Errorf("list:\n%s", out.String())
	}
	check(t, "list", out.String())
	for _, r := range []MCPAddRequest{
		{Name: "x", URL: "ftp://u:pw@example.com/mcp?key=sekrit"},
		{Name: "x", URL: "https://u:pw@example.com/mcp?key=sekrit with space"},
		{Name: "x", Connector: "https://u:pw@*.example.com/mcp?key=sekrit"},
		{Name: "x", Connector: "https://*/mcp?key=sekrit"},
	} {
		err := MCPAdd(r, &bytes.Buffer{})
		if err == nil {
			t.Fatalf("%+v was accepted", r)
		}
		check(t, "error", err.Error())
	}
}

// qm mcp list fails on a config it cannot read, and on invalid entries
// after listing the rest.
func TestMCPListBrokenConfig(t *testing.T) {
	cfg := mcpIsolate(t)
	writeCfg(t, cfg, `{not json`)
	var out bytes.Buffer
	if err := MCPList(&out); err == nil {
		t.Errorf("list of an unparseable config succeeded:\n%s", out.String())
	}
	if strings.Contains(out.String(), "empty") {
		t.Errorf("list calls a config it could not read empty:\n%s", out.String())
	}
	writeCfg(t, cfg, `{"mcp":{"good":{"connector":"https://g.example.com/mcp"},"bad":{"match":["text"]}}}`)
	out.Reset()
	err := MCPList(&out)
	if err == nil || !strings.Contains(err.Error(), "bad") {
		t.Errorf("list with an invalid entry: %v", err)
	}
	if !strings.Contains(out.String(), "good\n") {
		t.Errorf("the valid entry was not listed:\n%s", out.String())
	}
}
