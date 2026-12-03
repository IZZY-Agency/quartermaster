package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// An address whose path a URL normaliser would rewrite is not exact: Claude
// Code removes dot segments before it matches, so /a/.. is the root, which
// matches every path of the host. qm cannot mirror every normaliser, so it
// takes only a path that no normalisation changes.
func TestCheckAddressRefusesANoncanonicalPath(t *testing.T) {
	for _, a := range []string{
		"https://mail.example.com/mcp/..",
		"https://mail.example.com/mcp/../",
		"https://mail.example.com/./mcp",
		"https://mail.example.com/mcp/.",
		"https://mail.example.com/%2e%2e",
		"https://mail.example.com/%2E/mcp",
		"https://mail.example.com/mcp%2f..",
		"https://mail.example.com//",
		"https://mail.example.com//mcp",
		"https://mail.example.com/mcp//x",
		`https://mail.example.com/mcp\..`,
		"https://mail.example.com/${PATH}",
		"https://mail.example.com/mcp/%7e",
	} {
		if err := CheckAddress(a); err == nil || !strings.Contains(err.Error(), "is not an exact address") {
			t.Errorf("CheckAddress(%q) = %v, want a refusal", a, err)
		}
	}
	for _, a := range []string{"https://mail.example.com/mcp", "https://mail.example.com/v1/mcp/", "https://mail.example.com/a.b/mcp_x~1", "https://mail.example.com/.well-known/mcp"} {
		if err := CheckAddress(a); err != nil {
			t.Errorf("CheckAddress(%q) = %v, want it accepted", a, err)
		}
	}
}

// ReadRegular reads a regular file, at most max bytes; a special file (a
// FIFO with no writer would block an open forever), a folder or a larger
// file is an error, and a missing file is fs.ErrNotExist.
func TestReadRegular(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.json")
	if err := os.WriteFile(file, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadRegular(file, 100); err != nil || string(b) != `{"a":1}` {
		t.Errorf("regular file: %q, %v", b, err)
	}
	if _, err := ReadRegular(file, 3); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("too large: %v", err)
	}
	if _, err := ReadRegular(filepath.Join(dir, "none"), 100); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v, want fs.ErrNotExist", err)
	}
	if _, err := ReadRegular(dir, 100); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("folder: %v", err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadRegular(link, 100); err != nil || string(b) != `{"a":1}` {
		t.Errorf("a link to a regular file: %q, %v", b, err)
	}
	fifo := filepath.Join(dir, "fifo.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no FIFO here:", err)
	}
	done := make(chan error, 1)
	go func() { _, err := ReadRegular(fifo, 100); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("FIFO: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadRegular blocked on a FIFO")
	}
	// The MCP file reader uses it: a FIFO in place of a server file is said.
	if _, err := ReadMCPServers(fifo); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("ReadMCPServers on a FIFO: %v", err)
	}
}

// The config itself is read the same way: a FIFO at its path is an error at
// once, never a wait (qm mcp-launch loads it just before a worker starts).
func TestLoadRefusesAFIFO(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skip("no FIFO here:", err)
	}
	done := make(chan error, 1)
	go func() { _, err := Load(); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("Load: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked on a FIFO")
	}
}

// A server Claude Code skips at load is refused by name: one under a name
// it reserves for a built-in server, or a remote one whose literal address
// is not a valid one for its transport. An address with a ${VAR}, which
// Claude Code expands, is taken as written.
func TestReadMCPFileRefusesWhatClaudeCodeSkips(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct{ body, want string }{
		"reserved":         {`{"mcpServers":{"workspace":{"command":"npx"}}}`, `server "workspace": a name Claude Code reserves`},
		"reserved, spaced": {`{"mcpServers":{"Claude Browser":{"command":"npx"}}}`, `server "Claude Browser": a name Claude Code reserves`},
		"not a url":        {`{"mcpServers":{"s":{"type":"http","url":"not a url"}}}`, `server "s": its url is not a valid http or https address`},
		"wrong scheme":     {`{"mcpServers":{"s":{"type":"sse","url":"ftp://a.example.com/sse"}}}`, `server "s": its url is not a valid http or https address`},
		"ws over https":    {`{"mcpServers":{"s":{"type":"ws","url":"https://a.example.com/ws"}}}`, `server "s": its url is not a valid ws or wss address`},
		"no host":          {`{"mcpServers":{"s":{"type":"http","url":"https:///mcp"}}}`, `server "s": its url is not a valid http or https address`},
		"template":         {`{"mcpServers":{"s":{"type":"http","url":"https://${HOST}/mcp"}}}`, ""},
		"template scheme":  {`{"mcpServers":{"s":{"type":"http","url":"${URL}"}}}`, ""},
		"wss":              {`{"mcpServers":{"s":{"type":"ws","url":"wss://a.example.com/ws"}}}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
			if err := os.WriteFile(p, []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := ReadMCPFile(p)
			switch {
			case c.want == "" && err != nil:
				t.Errorf("refused: %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Errorf("error = %v, want one saying %q", err, c.want)
			}
		})
	}
}
