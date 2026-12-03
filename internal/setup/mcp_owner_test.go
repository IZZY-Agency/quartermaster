package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// addTracker adds the entry tracker with a file qm writes, and returns
// that file's path.
func addTracker(t *testing.T) string {
	t.Helper()
	if err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(qmDir(t), "tracker.json")
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// qm mcp remove deletes a file only when its ownership record, written when
// qm created it, still matches it; any other file at the managed path is
// kept and said.
func TestMCPRemoveNeedsOwnership(t *testing.T) {
	t.Run("a file the user put at the managed path", func(t *testing.T) {
		cfg := mcpIsolate(t)
		own := filepath.Join(qmDir(t), "tracker.json")
		writeCfg(t, own, `{"mcpServers":{"t":{"type":"http","url":"https://t.example.com/mcp"}}}`)
		writeCfg(t, cfg, `{"mcp":{"tracker":{"config":"`+own+`"}}}`)
		var out bytes.Buffer
		if err := MCPRemove("tracker", &out); err != nil {
			t.Fatal(err)
		}
		if !exists(t, own) {
			t.Error("a file qm has no record of making was deleted")
		}
		if entry(t, cfg, "tracker") != nil || !strings.Contains(out.String(), "kept its file") {
			t.Errorf("entry %v, output:\n%s", entry(t, cfg, "tracker"), out.String())
		}
	})
	t.Run("a file changed since qm wrote it", func(t *testing.T) {
		mcpIsolate(t)
		own := addTracker(t)
		writeCfg(t, own, `{"mcpServers":{"t":{"type":"http","url":"https://other.example.com/mcp"}}}`)
		var out bytes.Buffer
		if err := MCPRemove("tracker", &out); err != nil {
			t.Fatal(err)
		}
		if !exists(t, own) || !strings.Contains(out.String(), "kept its file") {
			t.Errorf("file kept %v, output:\n%s", exists(t, own), out.String())
		}
	})
	t.Run("the mcp folder replaced by a link", func(t *testing.T) {
		cfg := mcpIsolate(t)
		addTracker(t)
		moved := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.Rename(qmDir(t), moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, qmDir(t)); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := MCPRemove("tracker", &out); err != nil {
			t.Fatal(err)
		}
		if !exists(t, filepath.Join(moved, "tracker.json")) {
			t.Error("a file was deleted through a linked folder")
		}
		if entry(t, cfg, "tracker") != nil || !strings.Contains(out.String(), "kept its file") {
			t.Errorf("entry %v, output:\n%s", entry(t, cfg, "tracker"), out.String())
		}
	})
	t.Run("a file qm wrote", func(t *testing.T) {
		mcpIsolate(t)
		own := addTracker(t)
		var out bytes.Buffer
		if err := MCPRemove("tracker", &out); err != nil {
			t.Fatal(err)
		}
		if exists(t, own) || !strings.Contains(out.String(), "deleted its file") {
			t.Errorf("file kept %v, output:\n%s", exists(t, own), out.String())
		}
		if left, _ := os.ReadDir(qmDir(t)); len(left) != 0 {
			t.Errorf("remove left %v in the folder", left)
		}
	})
}

// qm mcp remove keeps a file that any other reference still reaches, by any
// spelling: a project_mcp path relative to its repository, a link, a path
// with dot segments; and one it cannot resolve.
func TestMCPRemoveKeepsAReferencedFile(t *testing.T) {
	for _, c := range []struct {
		name string
		ref  func(t *testing.T, own string) string // the project_mcp object
	}{
		{"relative to its repository", func(t *testing.T, own string) string {
			repo := filepath.Join(filepath.Dir(filepath.Dir(own)), "repo")
			return `{"` + repo + `":"../mcp/tracker.json"}`
		}},
		{"through a link", func(t *testing.T, own string) string {
			alias := filepath.Join(t.TempDir(), "alias.json")
			if err := os.Symlink(own, alias); err != nil {
				t.Fatal(err)
			}
			return `{"/work/repo":"` + alias + `"}`
		}},
		{"with dot segments", func(t *testing.T, own string) string {
			return `{"/work/repo":"` + filepath.Dir(own) + `/./tracker.json"}`
		}},
		{"a repository qm cannot resolve", func(t *testing.T, own string) string {
			return `{"work/repo":"x.json"}`
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := mcpIsolate(t)
			own := addTracker(t)
			writeCfg(t, cfg, `{"mcp":{"tracker":{"config":"`+own+`"}},"project_mcp":`+c.ref(t, own)+`}`)
			var out bytes.Buffer
			if err := MCPRemove("tracker", &out); err != nil {
				t.Fatal(err)
			}
			if !exists(t, own) || !strings.Contains(out.String(), "kept its file") {
				t.Errorf("file kept %v, output:\n%s", exists(t, own), out.String())
			}
		})
	}
}

// When the config cannot be saved after the file was taken away, the file
// comes back; an interrupted remove is finished by the next command.
func TestMCPRemoveRecoverable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	t.Run("the save fails", func(t *testing.T) {
		cfg := mcpIsolate(t)
		own := addTracker(t)
		before, _ := os.ReadFile(own)
		dir := filepath.Dir(cfg)
		if err := os.Chmod(dir, 0o500); err != nil { // no backup can be written
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if err := MCPRemove("tracker", &bytes.Buffer{}); err == nil {
			t.Fatal("remove succeeded without saving the config")
		}
		if after, err := os.ReadFile(own); err != nil || !bytes.Equal(after, before) {
			t.Fatalf("the file is not back as it was: %v", err)
		}
		if entry(t, cfg, "tracker") == nil {
			t.Fatal("the entry went")
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := MCPRemove("tracker", &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if exists(t, own) || entry(t, cfg, "tracker") != nil {
			t.Errorf("after the retry: file %v, entry %v", exists(t, own), entry(t, cfg, "tracker"))
		}
	})
	t.Run("interrupted before the save", func(t *testing.T) {
		cfg := mcpIsolate(t)
		own := addTracker(t)
		staged := filepath.Join(qmDir(t), ".tracker.json.qm-removing")
		if err := os.Rename(own, staged); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := MCPRemove("tracker", &out); err != nil {
			t.Fatal(err)
		}
		if exists(t, own) || exists(t, staged) || entry(t, cfg, "tracker") != nil || !strings.Contains(out.String(), "deleted its file") {
			t.Errorf("file %v, staged %v, entry %v, output:\n%s", exists(t, own), exists(t, staged), entry(t, cfg, "tracker"), out.String())
		}
	})
	t.Run("interrupted after the save", func(t *testing.T) {
		for _, next := range []string{"remove", "add"} {
			t.Run(next, func(t *testing.T) {
				cfg := mcpIsolate(t)
				own := addTracker(t)
				staged := filepath.Join(qmDir(t), ".tracker.json.qm-removing")
				if err := os.Rename(own, staged); err != nil {
					t.Fatal(err)
				}
				writeCfg(t, cfg, `{}`)
				var out bytes.Buffer
				var err error
				if next == "remove" {
					err = MCPRemove("tracker", &out)
				} else {
					err = MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &out)
				}
				if err != nil {
					t.Fatal(err)
				}
				if exists(t, staged) {
					t.Errorf("the file an interrupted remove left is still there:\n%s", out.String())
				}
			})
		}
	})
}

// qm mcp add writes a server file only into a config folder and an mcp
// folder that are real folders of this user that no one else can write,
// not reached through a link.
func TestMCPAddRefusesAnUnsafeFolder(t *testing.T) {
	t.Run("the config folder is a link", func(t *testing.T) {
		cfg := mcpIsolate(t)
		target := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(filepath.Dir(cfg)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Dir(cfg)); err != nil {
			t.Fatal(err)
		}
		err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "link") {
			t.Fatalf("error = %v, want a refusal of the linked folder", err)
		}
		if exists(t, filepath.Join(target, "mcp", "tracker.json")) {
			t.Error("a server file was written through the link")
		}
	})
	t.Run("the mcp folder can be written by others", func(t *testing.T) {
		cfg := mcpIsolate(t)
		writeCfg(t, cfg, `{}`)
		if err := os.Mkdir(qmDir(t), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(qmDir(t), 0o777); err != nil {
			t.Fatal(err)
		}
		err := MCPAdd(MCPAddRequest{Name: "tracker", URL: "https://tracker.example.com/mcp"}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "others") {
			t.Fatalf("error = %v, want a refusal of a folder others can write", err)
		}
		if exists(t, filepath.Join(qmDir(t), "tracker.json")) {
			t.Error("a server file was written")
		}
	})
}

// qm mcp list reads a relative project_mcp against its repository, and
// lists the valid entries before it fails on a wrong-typed one.
func TestMCPListResolvesAndListsTheValid(t *testing.T) {
	cfg := mcpIsolate(t)
	fixture := mcpFixture(t, "with-header.json")
	repo := filepath.Dir(filepath.Dir(fixture))
	writeCfg(t, cfg, `{"mcp":{
		"good":{"config":"`+fixture+`","match":["tracker"]},
		"bad":{"config":7},
		"worse":{"connector":"https://w.example.com/mcp","match":"text"}
	},"project_mcp":{"`+repo+`":"mcp/with-header.json"}}`)
	var out bytes.Buffer
	err := MCPList(&out)
	if err == nil || !strings.Contains(err.Error(), `"bad"`) || !strings.Contains(err.Error(), `"worse"`) {
		t.Errorf("error = %v, want one naming bad and worse", err)
	}
	s := out.String()
	for _, want := range []string{
		"good\n  file: " + fixture + " (readable)\n",
		"  " + repo + ": " + fixture + " (readable)\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("list lacks %q:\n%s", want, s)
		}
	}
	noSecrets(t, s)
}
