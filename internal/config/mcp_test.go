package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeFile writes the config file body under the isolated config folder.
func writeFile(t *testing.T, dir, body string) {
	t.Helper()
	p := filepath.Join(dir, "quartermaster", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMCPCatalogueDefaultsEmptyAndLoads(t *testing.T) {
	dir := isolate(t)
	c, err := Load()
	if err != nil || c.MCP == nil || len(c.MCP) != 0 {
		t.Fatalf("default mcp = %v, %v; want an empty catalogue", c.MCP, err)
	}
	writeFile(t, dir, `{"mcp":{"tracker":{"config":"/cfg/tracker.json","match":["Tracker","issue #"]},"design":{"config":"/cfg/design.json"},"mail":{"connector":"https://mail.example.com/mcp","match":["mailbox"]}}}`)
	c, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]MCPServer{
		"tracker": {Config: "/cfg/tracker.json", Match: []string{"Tracker", "issue #"}},
		"design":  {Config: "/cfg/design.json"},
		"mail":    {Connector: "https://mail.example.com/mcp", Match: []string{"mailbox"}},
	}
	if !reflect.DeepEqual(c.MCP, want) {
		t.Errorf("mcp = %+v, want %+v", c.MCP, want)
	}
	writeFile(t, dir, `{"mcp":null}`)
	if c, err = Load(); err != nil || c.MCP == nil {
		t.Errorf("null mcp = %v, %v; want the empty default", c.MCP, err)
	}
}

// A file the catalogue names is not read at load: a missing one is said only
// when a worker asks for that server.
func TestMCPCatalogueMissingFileIsNoLoadError(t *testing.T) {
	dir := isolate(t)
	writeFile(t, dir, `{"mcp":{"tracker":{"config":"/no/such/file.json","match":["tracker"]}}}`)
	if _, err := Load(); err != nil {
		t.Fatalf("Load = %v, want no error for a file that is not there", err)
	}
}

func TestMCPCatalogueBadEntryNamedByName(t *testing.T) {
	cases := []struct{ name, mcp, want string }{
		{"upper case name", `{"Tracker":{"config":"/a.json"}}`, `mcp["Tracker"]: the name must be`},
		{"space in name", `{"my tracker":{"config":"/a.json"}}`, `mcp["my tracker"]: the name must be`},
		{"leading hyphen", `{"-x":{"config":"/a.json"}}`, `mcp["-x"]: the name must be`},
		{"empty name", `{"":{"config":"/a.json"}}`, `mcp[""]: the name must be`},
		{"no file", `{"tracker":{"match":["tracker"]}}`, `mcp["tracker"]: config is empty`},
		{"relative file", `{"tracker":{"config":"tracker.json"}}`, `mcp["tracker"]: config "tracker.json" is not an absolute path`},
		{"empty pattern", `{"tracker":{"config":"/a.json","match":["tracker","  "]}}`, `mcp["tracker"]: match[1] has fewer than 3 characters`},
		{"short pattern", `{"tracker":{"config":"/a.json","match":["ab"]}}`, `mcp["tracker"]: match[0] has fewer than 3 characters`},
		{"long pattern", `{"tracker":{"config":"/a.json","match":["tracker","` + strings.Repeat("x", MaxMatch+1) + `"]}}`, `mcp["tracker"]: match[1] has more than 200 characters`},
		{"file and connector", `{"tracker":{"config":"/a.json","connector":"https://mcp.example.com/mcp"}}`, `mcp["tracker"]: both config and connector are set`},
		{"connector not an address", `{"mail":{"connector":"mail"}}`, `mcp["mail"]: connector is not an exact address: not http:// or https:// with a host`},
		{"connector any host", `{"mail":{"connector":"https://*"}}`, `mcp["mail"]: connector https://* is not an exact address: its host is not a plain host name`},
		{"connector wildcard host", `{"mail":{"connector":"https://*.example.com/mcp"}}`, `mcp["mail"]: connector https://*.example.com/mcp is not an exact address: its host is not a plain host name`},
		{"connector other scheme", `{"mail":{"connector":"ftp://mail.example.com/mcp"}}`, `mcp["mail"]: connector ftp://mail.example.com/mcp is not an exact address: not http:// or https://`},
		{"connector host only", `{"mail":{"connector":"https://mail.example.com"}}`, `mcp["mail"]: connector https://mail.example.com is not an exact address: no path`},
		{"connector root path", `{"mail":{"connector":"https://mail.example.com/"}}`, `mcp["mail"]: connector https://mail.example.com/ is not an exact address: no path`},
		{"connector wildcard path", `{"mail":{"connector":"https://mail.example.com/mcp/*"}}`, `mcp["mail"]: connector https://mail.example.com/mcp/* is not an exact address: a *`},
		{"connector query", `{"mail":{"connector":"https://mail.example.com/mcp?*"}}`, `mcp["mail"]: connector https://mail.example.com/mcp is not an exact address: a query`},
		{"connector fragment", `{"mail":{"connector":"https://mail.example.com/mcp#top"}}`, `mcp["mail"]: connector https://mail.example.com/mcp is not an exact address: a fragment`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := isolate(t)
			writeFile(t, dir, `{"privacy":{"local_model":"required"},"mcp":`+c.mcp+`}`)
			got, err := Load()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want one saying %q", err, c.want)
			}
			// As for a bad pseudonym, the config comes back as read.
			if got.Privacy.LocalModel != "required" {
				t.Errorf("config not returned as read: %+v", got.Privacy)
			}
		})
	}
}

func TestMCPCatalogueEveryBadEntryNamed(t *testing.T) {
	dir := isolate(t)
	writeFile(t, dir, `{"mcp":{"b":{"config":"x"},"a":{"config":""},"ok":{"config":"/ok.json"}}}`)
	_, err := Load()
	if err == nil {
		t.Fatal("no error for two bad entries")
	}
	msg := err.Error()
	ia, ib := strings.Index(msg, `mcp["a"]`), strings.Index(msg, `mcp["b"]`)
	if ia < 0 || ib < 0 || ia > ib || strings.Contains(msg, `mcp["ok"]`) {
		t.Errorf("error = %q, want a then b named, ok not", msg)
	}
}

func TestValidMCPName(t *testing.T) {
	for name, want := range map[string]bool{
		"tracker": true, "design-2": true, "a": true, "9x": true,
		"": false, "-a": false, "A": false, "a_b": false, "a b": false, "a.b": false,
		strings.Repeat("a", 64): true, strings.Repeat("a", 65): false,
	} {
		if got := ValidMCPName(name); got != want {
			t.Errorf("ValidMCPName(%q) = %v, want %v", name, got, want)
		}
	}
}

// MCPFiles are the files a restored worker may keep: the project_mcp files
// and the catalogue's, each once.
func TestMCPFiles(t *testing.T) {
	c := Defaults()
	c.ProjectMCP = map[string]string{"/r1": "/cfg/shared.json", "/r2": "/cfg/r2.json", "/r3": "rel/servers.json", "/r4": ""}
	c.MCP = map[string]MCPServer{
		"tracker": {Config: "/cfg/tracker.json"},
		"shared":  {Config: "/cfg/shared.json"},
		"mail":    {Connector: "https://mail.example.com/mcp"},
	}
	got := c.MCPFiles()
	want := []string{"/cfg/r2.json", "/cfg/shared.json", "/cfg/tracker.json", "/r3/rel/servers.json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MCPFiles = %v, want %v", got, want)
	}
}

// A relative project_mcp file is the repository's: resolved against its key,
// as a worker of it is launched in that folder.
func TestProjectMCPFile(t *testing.T) {
	c := Defaults()
	c.ProjectMCP = map[string]string{"/r1": "/cfg/a.json", "/r2": "servers.json", "/r3": "./sub/../b.json", "/r4": ""}
	for repo, want := range map[string]string{
		"/r1": "/cfg/a.json", "/r2": "/r2/servers.json", "/r3": "/r3/b.json", "/r4": "", "/none": "",
	} {
		if got := c.ProjectMCPFile(repo); got != want {
			t.Errorf("ProjectMCPFile(%q) = %q, want %q", repo, got, want)
		}
	}
}

// An address that is refused is named by scheme, host and path only: its
// user part and its query may hold a secret.
func TestCheckAddressNeverQuotesASecret(t *testing.T) {
	for _, a := range []string{
		"https://user:SECRET@localhost/mcp",
		"https://mail.example.com/mcp?key=SECRET",
		"https://mail.example.com/mcp#SECRET",
		"https://mail.example.com/mcp?key=SECRET&x=*",
		"https://user:SECRET@localhost",
		"htps://user:SECRET@localhost/mcp",
		"https://mail.example.com/%zzSECRET",
		"SECRET",
	} {
		err := CheckConnector(a)
		if err == nil {
			t.Errorf("CheckConnector(%q) = nil, want a refusal", a)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("CheckConnector(%q) = %q: it quotes the secret", a, err)
		}
	}
	for _, a := range []string{"https://mail.example.com/mcp", "http://127.0.0.1:3845/mcp", "https://Mail.Example.com:8443/v1/mcp/"} {
		if err := CheckConnector(a); err != nil {
			t.Errorf("CheckConnector(%q) = %v, want an exact address accepted", a, err)
		}
	}
}

func TestRedactURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://user:pw@localhost:8443/mcp?key=x#f": "https://localhost:8443/mcp",
		"https://mail.example.com":                   "https://mail.example.com",
		"mail":                                       "",
		"https://mail.example.com/%zz":               "",
		"":                                           "",
	} {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// A definition Claude Code cannot load is refused by name, never quoted.
func TestReadMCPFileChecksEachDefinition(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct{ body, want string }{
		"stdio":            {`{"mcpServers":{"s":{"command":"npx","args":["x"]}}}`, ""},
		"typed stdio":      {`{"mcpServers":{"s":{"type":"stdio","command":"npx"}}}`, ""},
		"http":             {`{"mcpServers":{"s":{"type":"http","url":"https://a.example.com/mcp"}}}`, ""},
		"streamable-http":  {`{"mcpServers":{"s":{"type":"streamable-http","url":"https://a.example.com/mcp"}}}`, ""},
		"sse":              {`{"mcpServers":{"s":{"type":"sse","url":"https://a.example.com/sse"}}}`, ""},
		"ws":               {`{"mcpServers":{"s":{"type":"ws","url":"wss://a.example.com/ws"}}}`, ""},
		"http no url":      {`{"mcpServers":{"s":{"type":"http"}}}`, `server "s": a http server with no url`},
		"stdio no command": {`{"mcpServers":{"s":{"args":["SECRET"]}}}`, `server "s": a stdio server with no command`},
		"url no type":      {`{"mcpServers":{"s":{"url":"https://a.example.com/mcp?k=SECRET"}}}`, `server "s": a url but no type`},
		"sdk":              {`{"mcpServers":{"s":{"type":"sdk"}}}`, `server "s": its type is not one Claude Code loads from a file`},
		"unknown type":     {`{"mcpServers":{"s":{"type":"SECRET","url":"https://a.example.com/mcp"}}}`, `server "s": its type is not one Claude Code loads from a file`},
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
			if err := os.WriteFile(p, []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := ReadMCPFile(p)
			// The check a server copied from elsewhere gets is the same one.
			var top struct{ MCPServers map[string]json.RawMessage }
			if json.Unmarshal([]byte(c.body), &top) != nil {
				t.Fatal("fixture")
			}
			_, one := CheckMCPDefinition(top.MCPServers["s"])
			if (one == nil) != (err == nil) || (one != nil && !strings.Contains(err.Error(), one.Error())) {
				t.Errorf("CheckMCPDefinition = %v, ReadMCPFile = %v: not the same check", one, err)
			}
			switch {
			case c.want == "" && err != nil:
				t.Errorf("refused: %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Errorf("error = %v, want one saying %q", err, c.want)
			case err != nil && strings.Contains(err.Error(), "SECRET"):
				t.Errorf("error = %q quotes the definition", err)
			}
		})
	}
}
