package config

import "testing"

// A literal address is checked in full; only a ${...} placeholder is Claude
// Code's to expand (round 4, finding 10).
func TestMCPDefinitionCheckURLs(t *testing.T) {
	cases := []struct {
		name string
		d    MCPDefinition
		ok   bool
	}{
		{"plain https", MCPDefinition{Type: "http", URL: "https://example.com/mcp"}, true},
		{"template host", MCPDefinition{Type: "http", URL: "https://${HOST}/mcp"}, true},
		{"template whole", MCPDefinition{Type: "http", URL: "${URL}"}, true},
		{"template with default", MCPDefinition{Type: "http", URL: "${HOST:-example.com}/mcp"}, true},
		{"dollar in path, wrong scheme", MCPDefinition{Type: "http", URL: "ftp://example.com/$metadata"}, false},
		{"dollar in path, ok scheme", MCPDefinition{Type: "http", URL: "https://example.com/$metadata"}, true},
		{"port without host", MCPDefinition{Type: "http", URL: "https://:8080/mcp"}, false},
		{"dollar in path, port without host", MCPDefinition{Type: "http", URL: "https://:8080/$x"}, false},
		{"ws scheme on http type", MCPDefinition{Type: "http", URL: "wss://example.com/$x"}, false},
		{"ws ok", MCPDefinition{Type: "ws", URL: "wss://example.com/mcp"}, true},
	}
	for _, c := range cases {
		err := c.d.Check()
		if (err == nil) != c.ok {
			t.Errorf("%s: Check() = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}
