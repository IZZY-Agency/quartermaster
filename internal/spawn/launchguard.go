package spawn

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// MCPLaunchCommand is the qm command the launch line of a worker with MCP
// servers runs in place of claude: qm mcp-launch --servers JSON -- claude
// ARGS. It runs GuardLaunch, then executes claude, so the last check is the
// one just before the session starts, in the environment it starts with.
const MCPLaunchCommand = "mcp-launch"

// launchWords are the words that put a worker's claude command through qm
// mcp-launch, with its servers: the executable l.Exe, else the qm in qmDir
// (the one that made the line; "" for the one PATH finds); and, when l has
// one, the config file mcp-launch reads.
func launchWords(servers []route.MCPServer, qmDir string, l route.Launcher) []string {
	b, err := json.Marshal(servers)
	if err != nil {
		// A list of strings always marshals; an empty list fails closed:
		// GuardLaunch refuses a worker with no server.
		b = []byte("[]")
	}
	qm := "qm"
	switch {
	case l.Exe != "":
		qm = l.Exe
	case qmDir != "":
		qm = filepath.Join(qmDir, "qm")
	}
	w := []string{qm, MCPLaunchCommand, "--servers", string(b)}
	if l.Config != "" {
		w = append(w, "--config", l.Config)
	}
	return append(w, "--")
}

// GuardLaunch checks a worker with MCP servers again, just before it
// starts, in cwd, the command args (claude and its flags), in qm's own
// environment, which claude inherits. Each server must still be the entry
// it was given (a file with its recorded identity, RestoreMCP dropping
// nothing); args must be claude with only the options qm writes, exactly
// the --mcp-config files of those servers, and, for a worker with a
// connector, the allowlist they give and no --strict-mcp-config (for one
// without, the strict flag and no allowlist), its settings holding only the
// keys qm writes; and for a connector the guard must pass, for
// CLAUDE_CONFIG_DIR as it is set now (unset: the home folder of now). What
// Claude Code reads after it starts (settings it reloads while it runs) is
// beyond any check made before.
func GuardLaunch(cfg config.Config, servers []route.MCPServer, cwd string, args []string) error {
	what := "MCP servers"
	if slices.ContainsFunc(servers, func(s route.MCPServer) bool { return s.Connector != "" }) {
		what = "connector"
	}
	refuse := func(why string) error {
		return mcpGuard(what + " refused at launch: " + why)
	}
	if len(servers) == 0 {
		return refuse("the worker has no MCP server to check")
	}
	for _, s := range servers {
		if s.Config != "" && !strings.HasPrefix(s.Rev, revVersion) {
			return refuse(fmt.Sprintf("its MCP server %s has no recorded identity, so qm cannot tell its file still defines what it was given", s.Label()))
		}
	}
	env := map[string]string{claudeConfigEnv: os.Getenv(claudeConfigEnv)}
	prof, warn := RestoreMCP(cfg, route.Profile{MCP: servers, Env: env}, cwd)
	switch {
	case warn != "":
		return refuse(warn)
	case len(prof.MCP) != len(servers):
		return refuse("not every MCP server it was given is still there")
	case what == "connector" && len(prof.MCPAllow) == 0:
		return refuse("the worker's connector has no allowlist")
	}
	if err := checkLaunchArgs(args, mcpFiles(prof.MCP), prof.MCPAllow); err != nil {
		return refuse(err.Error())
	}
	return nil
}

// launchValued are the options qm writes in a worker's launch line that
// take a value; launchBare those that take none.
var (
	launchValued = []string{"--model", "--effort", "--autocompact", "--mcp-config", "--settings", "--plugin-dir", "-n", "--session-id", "--resume", "--permission-mode"}
	launchBare   = []string{"--strict-mcp-config", "--dangerously-skip-permissions"}
)

// checkLaunchArgs says whether args are claude with only the options qm
// writes (and a last first prompt), the MCP files files, and the allowlist
// allow with no strict flag, or, with no allowlist, the strict flag.
func checkLaunchArgs(args, files []string, allow []route.MCPAllow) error {
	if len(args) == 0 || args[0] != "claude" {
		return fmt.Errorf("the launch line does not start claude")
	}
	var gotFiles []string
	var gotAllow []route.MCPAllow
	strict, settings := false, 0
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case slices.Contains(launchBare, a):
			strict = strict || a == "--strict-mcp-config"
		case slices.Contains(launchValued, a):
			if i+1 >= len(args) {
				return fmt.Errorf("the launch line ends with %s", a)
			}
			v := args[i+1]
			i++
			switch a {
			case "--mcp-config":
				gotFiles = append(gotFiles, v)
			case "--settings":
				settings++
				var err error
				if gotAllow, err = launchAllow(v); err != nil {
					return err
				}
			}
		case i == len(args)-1 && !strings.HasPrefix(a, "-"):
			// The first prompt, the line's last word.
		case strings.HasPrefix(a, "-"):
			name, _, _ := strings.Cut(a, "=")
			return fmt.Errorf("the launch line has %s, which qm does not write there", name)
		default:
			return fmt.Errorf("the launch line has an argument qm does not write there")
		}
	}
	switch {
	case !slices.Equal(gotFiles, files):
		return fmt.Errorf("the launch line's --mcp-config files are not the worker's servers'")
	case settings != 1 || !slices.Equal(gotAllow, allow):
		return fmt.Errorf("the launch line's allowlist is not the one the worker's servers give")
	case strict == (len(allow) > 0):
		if strict {
			return fmt.Errorf("the launch line has --strict-mcp-config, which drops the connector")
		}
		return fmt.Errorf("the launch line has no --strict-mcp-config, so other servers would load")
	}
	return nil
}

// launchAllow is the allowlist of the settings JSON v, read by the exact
// shape qm writes (settingsJSON): a key it does not write (another spelling
// of one included), a key twice, or a value of another kind is an error.
func launchAllow(v string) ([]route.MCPAllow, error) {
	notQM := fmt.Errorf("the launch line's --settings is not JSON qm reads")
	m, err := strictObject([]byte(v))
	if err != nil {
		return nil, notQM
	}
	for k, raw := range m {
		switch k {
		case "enabledPlugins":
			var plugins map[string]bool
			if _, err := strictObject(raw); err != nil || json.Unmarshal(raw, &plugins) != nil {
				return nil, fmt.Errorf("the launch line's enabledPlugins is not one qm reads")
			}
		case "syncClaudeAiPlugins":
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return nil, fmt.Errorf("the launch line's syncClaudeAiPlugins is not one qm reads")
			}
		case notifChannelKey:
			// A quiet worker's (settingsJSON): only the value qm writes.
			var s string
			if json.Unmarshal(raw, &s) != nil || s != notifChannelOff {
				return nil, fmt.Errorf("the launch line's %s is not one qm writes", notifChannelKey)
			}
		case "permissions":
			perm, err := strictObject(raw)
			if err != nil {
				return nil, fmt.Errorf("the launch line's permissions are not ones qm reads")
			}
			for pk, pv := range perm {
				var rules []string
				if pk != "allow" || json.Unmarshal(pv, &rules) != nil || rules == nil {
					return nil, fmt.Errorf("the launch line's permissions have a setting qm does not write there")
				}
			}
		case "allowedMcpServers":
		default:
			return nil, fmt.Errorf("the launch line's --settings has a key qm does not write there")
		}
	}
	raw, ok := m["allowedMcpServers"]
	if !ok {
		return nil, nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil, fmt.Errorf("the launch line's allowlist is not one qm reads")
	}
	out := make([]route.MCPAllow, 0, len(list))
	for _, item := range list {
		e, err := strictObject(item)
		if err != nil {
			return nil, fmt.Errorf("the launch line's allowlist is not one qm reads")
		}
		var a route.MCPAllow
		for k, rawVal := range e {
			var val string
			if json.Unmarshal(rawVal, &val) != nil {
				return nil, fmt.Errorf("the launch line's allowlist is not one qm reads")
			}
			switch k {
			case "serverUrl":
				a.ServerURL = val
			case "serverName":
				a.ServerName = val
			default:
				return nil, fmt.Errorf("the launch line's allowlist has an entry qm does not write")
			}
		}
		if len(e) != 1 {
			return nil, fmt.Errorf("the launch line's allowlist has an entry qm does not write")
		}
		out = append(out, a)
	}
	return out, nil
}

// strictObject reads the JSON object raw into its members, unread, and
// refuses what is not an object (null included), anything after it, and a
// key written twice, which a map would silently collapse.
func strictObject(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("not an object")
	}
	m := map[string]json.RawMessage{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if _, dup := m[k]; dup {
			return nil, fmt.Errorf("a key twice")
		}
		m[k] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("text after the object")
	}
	return m, nil
}
