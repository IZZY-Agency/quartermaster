package route

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A Record logged before the MCP catalogue held one file as a string; it
// still loads, as that one server.
func TestProfileReadsOldAndNewMCP(t *testing.T) {
	cases := []struct {
		name, profile string
		want          []MCPServer
		allow         []MCPAllow
	}{
		{"none", `{"autocompact":250000}`, nil, nil},
		{"old string", `{"autocompact":250000,"mcp_config":"/cfg/mcp.json"}`, []MCPServer{{Config: "/cfg/mcp.json"}}, nil},
		{"new list", `{"autocompact":250000,"mcp":[{"config":"/cfg/repo.json"},{"name":"tracker","config":"/cfg/tracker.json"}]}`,
			[]MCPServer{{Config: "/cfg/repo.json"}, {Name: "tracker", Config: "/cfg/tracker.json"}}, nil},
		{"new list wins over old string", `{"mcp_config":"/cfg/old.json","mcp":[{"name":"tracker","config":"/cfg/tracker.json"}]}`,
			[]MCPServer{{Name: "tracker", Config: "/cfg/tracker.json"}}, nil},
		// The allowlist is made again from the servers at a restore: one an
		// earlier build wrote is not read back.
		{"connector with allowlist", `{"mcp":[{"name":"mail","connector":"https://mail.example.com/mcp"}],"mcp_allow":[{"serverUrl":"https://mail.example.com/mcp"},{"serverCommand":["npx","x"]}]}`,
			[]MCPServer{{Name: "mail", Connector: "https://mail.example.com/mcp"}}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var r Record
			line := `{"time":"2026-12-01T10:00:00Z","kind":"worker","name":"w","decision":{"kind":"worker","tier":{"model":"sonnet","effort":"low"},"profile":` + c.profile + `}}`
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatal(err)
			}
			p := r.Decision.Profile
			if !reflect.DeepEqual(p.MCP, c.want) || !reflect.DeepEqual(p.MCPAllow, c.allow) {
				t.Errorf("mcp = %+v allow %+v, want %+v allow %+v", p.MCP, p.MCPAllow, c.want, c.allow)
			}
			if strings.Contains(c.profile, "autocompact") && p.Autocompact != 250000 {
				t.Errorf("autocompact = %d: the other fields must still load", p.Autocompact)
			}
		})
	}
}

// A wrong-typed entry of the mcp list is dropped and counted; the record,
// its other servers and its other fields still load.
func TestProfileDropsAnUnreadableMCPEntry(t *testing.T) {
	for _, c := range []struct {
		name   string
		mcp    string
		want   []MCPServer
		unread int
	}{
		{"one bad entry", `[{"name":"tracker","config":"/cfg/t.json"},{"name":5},"x"]`, []MCPServer{{Name: "tracker", Config: "/cfg/t.json"}}, 2},
		{"not a list", `"tracker"`, nil, 1},
		{"null", `null`, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var r Record
			line := `{"time":"2026-12-01T10:00:00Z","kind":"worker","name":"w","decision":{"kind":"worker","tier":{"model":"sonnet","effort":"low"},"profile":{"autocompact":250000,"mcp":` + c.mcp + `}}}`
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatalf("the record does not load: %v", err)
			}
			p := r.Decision.Profile
			if !reflect.DeepEqual(p.MCP, c.want) || p.MCPUnread != c.unread || p.Autocompact != 250000 {
				t.Errorf("mcp %+v unread %d autocompact %d; want %+v, %d, 250000", p.MCP, p.MCPUnread, p.Autocompact, c.want, c.unread)
			}
		})
	}
}

// A profile is written with the list only: the old key is never written,
// nor the allowlist, which may name a server's address.
func TestProfileWritesListOnly(t *testing.T) {
	b, err := json.Marshal(Profile{Autocompact: 1, MCP: []MCPServer{{Name: "tracker", Config: "/cfg/t.json"}}, MCPAllow: []MCPAllow{{ServerURL: "https://tracker.example.com/mcp"}, {ServerName: "fs"}}})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, "mcp_config") || strings.Contains(s, "mcp_allow") || strings.Contains(s, "tracker.example.com") ||
		!strings.Contains(s, `"mcp":[{"name":"tracker","config":"/cfg/t.json"}]`) {
		t.Errorf("profile = %s", s)
	}
}

func TestMCPServerLabel(t *testing.T) {
	for _, c := range []struct {
		s    MCPServer
		want string
	}{
		{MCPServer{Config: "/cfg/repo.json"}, "project_mcp"},
		{MCPServer{Name: "tracker", Config: "/cfg/t.json"}, "tracker"},
		{MCPServer{Name: "mail", Connector: "https://mail.example.com/mcp"}, "mail (connector)"},
	} {
		if got := c.s.Label(); got != c.want {
			t.Errorf("Label(%+v) = %q, want %q", c.s, got, c.want)
		}
	}
}
