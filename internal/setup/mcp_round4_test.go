package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// editInPlace changes the file at path through the same inode and gives it
// back its modification time, so only its bytes tell the edit.
func editInPlace(t *testing.T, path string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteString(" "); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
}

// A move interrupted between its link and its unlink leaves the file under
// both names; the next remove reconciles them instead of failing on the
// set-aside name forever.
func TestMCPRemoveReconcilesAFileUnderTwoNames(t *testing.T) {
	cfg := mcpIsolate(t)
	own := addTracker(t)
	staged := filepath.Join(qmDir(t), stagedName("tracker"))
	if err := os.Link(own, staged); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := MCPRemove("tracker", &out); err != nil {
		t.Fatalf("MCPRemove: %v\n%s", err, out.String())
	}
	if exists(t, own) || exists(t, staged) {
		t.Errorf("remove left a name of the file qm wrote:\n%s", out.String())
	}
	if entry(t, cfg, "tracker") != nil {
		t.Error("the entry stayed in the catalogue")
	}
}

// Every form of qm mcp add finishes an interrupted remove of its name, as
// the README says, not only the forms that write a file.
func TestMCPAddOfEveryFormFinishesAnInterruptedRemove(t *testing.T) {
	for _, form := range []string{"file", "connector"} {
		t.Run(form, func(t *testing.T) {
			cfg := mcpIsolate(t)
			own := addTracker(t)
			staged := filepath.Join(qmDir(t), stagedName("tracker"))
			if err := os.Rename(own, staged); err != nil {
				t.Fatal(err)
			}
			writeCfg(t, cfg, "{}\n") // the remove saved the config
			r := MCPAddRequest{Name: "tracker", Connector: "https://tracker.example.com/mcp"}
			if form == "file" {
				mine := filepath.Join(t.TempDir(), "mine.mcp.json")
				writeCfg(t, mine, "{\"mcpServers\":{\"mine\":{\"type\":\"http\",\"url\":\"https://mine.example.com/mcp\"}}}\n")
				r = MCPAddRequest{Name: "tracker", File: mine}
			}
			var out bytes.Buffer
			if err := MCPAdd(r, &out); err != nil {
				t.Fatalf("MCPAdd: %v", err)
			}
			if exists(t, staged) {
				t.Errorf("add --%s left the file an interrupted remove set aside:\n%s", form, out.String())
			}
		})
	}
}

// The set-aside file is checked against its record before it is deleted:
// one edited in place since (same inode, same time) is kept.
func TestMCPRemoveCommitKeepsAStagedFileEditedInPlace(t *testing.T) {
	cfg := mcpIsolate(t)
	addTracker(t)
	rm := setAside(t, cfg)
	staged := filepath.Join(qmDir(t), stagedName("tracker"))
	editInPlace(t, staged)
	said := rm.commit()
	if !exists(t, staged) {
		t.Error("the commit deleted a set-aside file edited since")
	}
	if !strings.Contains(said, staged) {
		t.Errorf("the commit does not name the file it kept: %q", said)
	}
}

// A rollback does not put back a set-aside file edited since as if it were
// the one qm wrote: it stays where it is, and the error says so.
func TestMCPRemoveUndoKeepsAStagedFileEditedInPlace(t *testing.T) {
	cfg := mcpIsolate(t)
	own := addTracker(t)
	rm := setAside(t, cfg)
	staged := filepath.Join(qmDir(t), stagedName("tracker"))
	editInPlace(t, staged)
	if err := rm.undo(); err == nil {
		t.Error("undo put back a set-aside file edited since")
	}
	if exists(t, own) || !exists(t, staged) {
		t.Error("undo moved a set-aside file edited since")
	}
}

// Undo decides whether the config was edited from the bytes it read, not a
// second read that may fail.
func TestUndoJudgesTheEditOnTheBytesItRead(t *testing.T) {
	init := []byte("{}\n")
	if configEdited(init, sha(init)) {
		t.Error("the config init wrote counts as edited")
	}
	if !configEdited([]byte("{\"x\":1}\n"), sha(init)) {
		t.Error("an edited config counts as unedited")
	}
}

// qm mcp add --url writes its server under the entry's name: a name Claude
// Code reserves is refused before anything is written.
func TestMCPAddURLRefusesAReservedName(t *testing.T) {
	cfg := mcpIsolate(t)
	var out bytes.Buffer
	if err := MCPAdd(MCPAddRequest{Name: "workspace", URL: "https://tracker.example.com/mcp"}, &out); err == nil {
		t.Fatalf("MCPAdd took the reserved name workspace:\n%s", out.String())
	}
	if exists(t, filepath.Join(qmDir(t), "workspace.json")) || exists(t, cfg) {
		t.Error("a refused add left its file or entry")
	}
}

// The login hint recommends only a server --from-claude would take.
func TestMCPAddHintSkipsAServerTheImportRefuses(t *testing.T) {
	for name, def := range map[string]string{
		"workspace": `{"type":"http","url":"https://tracker.example.com/mcp"}`,
		"broken":    `{"type":"http","url":"https://tracker.example.com/mcp","args":"not a list"}`,
	} {
		t.Run(name, func(t *testing.T) {
			mcpIsolate(t)
			state := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")
			writeCfg(t, state, `{"mcpServers":{"`+name+`":`+def+`}}`)
			var out bytes.Buffer
			if err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &out); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "--from-claude") {
				t.Errorf("the hint recommends importing %s, which --from-claude refuses:\n%s", name, out.String())
			}
		})
	}
}

// --from-claude and --file errors never quote the value given, even a plain
// short one, which may be a token pasted by mistake.
func TestMCPAddSourceErrorsOmitTheValue(t *testing.T) {
	mcpIsolate(t)
	state := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")
	const tok = "plaintoken42"
	for _, c := range []struct {
		state string
		r     MCPAddRequest
	}{
		{`{"mcpServers":{}}`, MCPAddRequest{Name: "x", FromClaude: tok}},
		{`{"mcpServers":{"` + tok + `":{"type":"http","url":"https://a.example.com/mcp","args":"bad"}}}`, MCPAddRequest{Name: "x", FromClaude: tok}},
		{`{"mcpServers":{}}`, MCPAddRequest{Name: "x", File: "/no/such/" + tok + ".json"}},
	} {
		writeCfg(t, state, c.state)
		r := c.r
		err := MCPAdd(r, &bytes.Buffer{})
		if err == nil {
			t.Fatalf("%+v: no error", r)
		}
		if strings.Contains(err.Error(), tok) {
			t.Errorf("%+v: the error quotes the value: %v", r, err)
		}
	}
}
