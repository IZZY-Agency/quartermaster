// Package route decides the model and effort for a worker or a review. This
// file holds the types other packages share; the routing itself comes later.
package route

import (
	"context"
	"encoding/json"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/privacy"
	"github.com/IZZY-Agency/quartermaster/internal/typesafe"
)

// Tier is a Claude model and effort. Model: sonnet|opus|fable|haiku.
// Effort: low|medium|high|xhigh|max. It must stay convertible to and from
// policy.Tier (same fields, same order).
type Tier struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// CodexTier is a Codex model and reasoning effort (effort at most xhigh).
type CodexTier struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// MCPServer is an MCP server a worker is launched with. Name is its
// catalogue name ("" for the repository's project_mcp file); Config is the
// file that defines it, or Connector the address pattern of an account
// connector. Rev, for a file, is the identity of the servers it defined when
// the worker was given it (a hash of their names, transports and endpoints,
// never of a header or an environment value): a restore keeps the file only
// while it still defines those servers. A Record logged before it has none,
// and is restored by the file's path alone.
type MCPServer struct {
	Name      string `json:"name,omitempty"`
	Config    string `json:"config,omitempty"`
	Connector string `json:"connector,omitempty"`
	Rev       string `json:"rev,omitempty"`
}

// Label is how the server is named to the coordinator: its catalogue name,
// "project_mcp" for the repository's file, a connector marked as one.
func (s MCPServer) Label() string {
	name := s.Name
	if name == "" {
		name = "project_mcp"
	}
	if s.Connector != "" {
		name += " (connector)"
	}
	return name
}

// MCPAllow is one allowedMcpServers entry of a worker's settings: a remote
// server by its exact address (ServerURL), or a stdio server by its name
// (ServerName), never by its command and arguments, which may hold a secret.
type MCPAllow struct {
	ServerURL  string `json:"serverUrl,omitempty"`
	ServerName string `json:"serverName,omitempty"`
}

// Profile is how a worker session is launched. PluginsOn are the plugins on
// in the session; PluginsOff the user's plugins switched off for it.
type Profile struct {
	Autocompact int `json:"autocompact"`
	// Model is the model id the config pinned the tier's model name to when
	// the worker was spawned; "" passes the name, which Claude Code resolves.
	Model      string   `json:"model,omitempty"`
	PluginsOn  []string `json:"plugins_on,omitempty"`
	PluginsOff []string `json:"plugins_off,omitempty"`
	PluginDirs []string `json:"plugin_dirs,omitempty"`
	// MCP are the worker's MCP servers, the repository's project_mcp file
	// first. A Record logged before the catalogue held one file as the
	// string mcp_config; it loads as that one server (UnmarshalJSON).
	MCP []MCPServer `json:"mcp,omitempty"`
	// MCPUnread counts the recorded mcp entries that did not load (a value
	// of the wrong kind): dropped, so the rest of the Record still loads,
	// and said at a restore. Never written.
	MCPUnread int `json:"-"`
	// MCPAllow, set only for a worker given an account connector, is the
	// allowlist it starts with instead of --strict-mcp-config: the connectors'
	// addresses and the servers of its files. It is never written to a
	// Record: a restore makes it again from MCP and the config of the day.
	MCPAllow []MCPAllow `json:"-"`
	// Env is the worker's environment; for a connector worker it holds
	// CLAUDE_CONFIG_DIR, the Claude Code folder the guard checked ("" for
	// none set), which its launch line binds.
	Env map[string]string `json:"env,omitempty"`
	// Permission holds the permission flags copied from the coordinator.
	Permission []string `json:"permission,omitempty"`
	// KeepClaudeAiPlugins leaves claude.ai plugin sync on: a plugin the
	// session needs comes from it. False switches the sync off.
	KeepClaudeAiPlugins bool `json:"keep_claude_ai_plugins,omitempty"`
	// Quiet starts the worker quiet in agterm: its row is not painted by
	// agterm's status hooks and Claude Code sends no terminal notification.
	// It is decided for each launch (an unattended worker in agterm) and not
	// recorded; Decision.Attended is the recorded choice.
	Quiet bool `json:"-"`
	// Attended is the launch's Decision.Attended: the worker's line then
	// says so (QM_ATTENDED), and its questions to the owner go on the list.
	// Not recorded, as Quiet.
	Attended bool `json:"-"`
	// Launch is what a launch line of the day says: never written to a
	// Record, set by whoever builds the line.
	Launch Launcher `json:"-"`
}

// Launcher is what the launch line of a worker with MCP servers needs from
// the qm that makes it: Exe, the path of the running qm executable (it runs
// qm mcp-launch; "" for the qm in the line's folder, or PATH's), and
// Config, the absolute path of the config file it read, which mcp-launch
// reads again whatever environment the terminal starts the line in ("" for
// the config of that environment).
type Launcher struct {
	Exe, Config string
}

// UnmarshalJSON reads a Profile, and the one file of an old Record's
// mcp_config as its only server when it has no mcp list. The mcp list is
// read entry by entry: one of the wrong kind is dropped and counted
// (MCPUnread), never the whole Record.
func (p *Profile) UnmarshalJSON(b []byte) error {
	type plain Profile
	var v struct {
		plain
		MCP       json.RawMessage `json:"mcp"`
		MCPConfig string          `json:"mcp_config"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*p = Profile(v.plain)
	p.MCP, p.MCPUnread = nil, 0
	if len(v.MCP) > 0 && string(v.MCP) != "null" {
		var entries []json.RawMessage
		if json.Unmarshal(v.MCP, &entries) != nil {
			p.MCPUnread = 1
		}
		for _, e := range entries {
			var s MCPServer
			if json.Unmarshal(e, &s) != nil {
				p.MCPUnread++
				continue
			}
			p.MCP = append(p.MCP, s)
		}
	}
	if len(p.MCP) == 0 && p.MCPUnread == 0 && v.MCPConfig != "" {
		p.MCP = []MCPServer{{Config: v.MCPConfig}}
	}
	return nil
}

// Decision is what route picked and why. Kind: worker|review.
type Decision struct {
	Kind      string         `json:"kind"`
	Tier      Tier           `json:"tier"`
	Codex     *CodexTier     `json:"codex,omitempty"`
	Row       string         `json:"row,omitempty"`
	Reasons   []string       `json:"reasons,omitempty"`
	Local     bool           `json:"local,omitempty"`
	JevOff    bool           `json:"jev_off,omitempty"`
	Judgments map[string]any `json:"judgments,omitempty"`
	Profile   *Profile       `json:"profile,omitempty"`
	// Attended, for a worker, says whether the owner tends it in its tab
	// (qm spawn worker --attended) or the coordinator does (quiet in agterm).
	// nil, in a Record from before the choice existed, follows the config's
	// default (worker.quiet).
	Attended *bool `json:"attended,omitempty"`
	// Table is what the table would have picked, kept when the pick was
	// forced or the coordinator's hint decided it: every row force, local or
	// local-error, and a row the hint moved with Jev off. A Record logged
	// before it was kept has none.
	Table *TablePick `json:"table,omitempty"`
	// HandoffWarning, for a worker, is the signal of the handoff warning
	// shown at its spawn (HandoffSignal: "feature/L", "row m"...), set only
	// when it was shown. A Record from before the warning, or with the
	// warning switched off, has none.
	HandoffWarning string `json:"handoff_warning,omitempty"`
	// Errors is the full text of the failures behind a fixed reason, for the
	// stderr of the person who ran the command. It may quote the brief or the
	// review prompt, so it is never written: not to the log, a job or --json.
	Errors []string `json:"-"`
}

// TablePick is the table's own pick for a Decision that did not take it: for
// a forced one the unforced pick, for one the hint decided the pick without
// the hint. Codex is a review's Codex tier, when Codex was available. Whether
// Jev judged it shows in the Decision's Judgments.
type TablePick struct {
	Row   string     `json:"row"`
	Tier  Tier       `json:"tier"`
	Codex *CodexTier `json:"codex,omitempty"`
}

// IsAttended is d.Attended, or, when the decision records none, the config's
// default: attended when workers are not quiet (quietDefault false).
func (d Decision) IsAttended(quietDefault bool) bool {
	if d.Attended != nil {
		return *d.Attended
	}
	return !quietDefault
}

// An up Record says which session is a project's coordinator: its Role is
// CoordinatorRole, or, for the session qm up adopts, its Action is AdoptAction
// and its Detail CoordinatorRole.
const (
	AdoptAction     = "adopt"
	CoordinatorRole = "coordinator"
)

// Record is one line of the decision log. Kind:
// worker|review|guard|error|question|up|problem, or go (the coordinator's go
// for a review round past the round limit, its Round the round it was given
// for, as the limit counts rounds: reviewin.Rounds).
// Project is the repository's top-level path and Branch its current branch;
// review rounds are counted per project and branch. For a review record,
// Detail is compact JSON: {"verdict":"...","p1":n,"p2":n,"p3":n}, with
// "problems":n when the reviewer reported any. For a problem record (package
// problem), Detail is the problem's text and Name the session's name, or the
// review's id when Type is "review". Session is
// the Claude session id of the session the record came from: the one a hook ran
// in or that ran qm spawn review, and on a worker record the one that ran qm
// spawn worker; "" when not known. ClaudeSession, on a worker record, is the
// session id qm gave the worker it launched (claude --session-id), which names
// its transcript.
type Record struct {
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"`
	Project string    `json:"project,omitempty"`
	Branch  string    `json:"branch,omitempty"`
	Session string    `json:"session,omitempty"`
	// ClaudeSession is the worker's own Claude session id (worker records).
	ClaudeSession string    `json:"claude_session,omitempty"`
	Name          string    `json:"name,omitempty"`
	Type          string    `json:"type,omitempty"`
	Size          string    `json:"size,omitempty"`
	Round         int       `json:"round,omitempty"`
	Decision      *Decision `json:"decision,omitempty"`
	Override      string    `json:"override,omitempty"`
	Rule          string    `json:"rule,omitempty"`
	Action        string    `json:"action,omitempty"`
	Detail        string    `json:"detail,omitempty"`
	// Cwd is the folder a worker or coordinator session started in.
	Cwd string `json:"cwd,omitempty"`
	// Worktree and WorktreeBranch are the git worktree qm made for a worker
	// (qm spawn worker --worktree) and its branch: qm finish removes these.
	Worktree       string `json:"worktree,omitempty"`
	WorktreeBranch string `json:"worktree_branch,omitempty"`
	// UpProject ties a session to the qm up project it belongs to.
	UpProject string `json:"up_project,omitempty"`
	// BaseName is the name a worker was given with --name, before qm added the
	// project prefix (Name has it); "" for a worker spawned without one.
	BaseName string `json:"base_name,omitempty"`
	// Replaces is the Claude session id a fresh session took over from.
	Replaces string `json:"replaces,omitempty"`
	// TermLauncher and TermID name the terminal session a worker was
	// started in (worker records): the launcher (agterm, tmux) and its id
	// for the session, so qm down closes it and qm up pins it again.
	TermLauncher string `json:"term_launcher,omitempty"`
	TermID       string `json:"term_id,omitempty"`
	// DefaultModel is the model qm itself gave the coordinator session the
	// Record is about (up.coordinator_model); "" when the user chose one, or
	// none was given (up records).
	DefaultModel string `json:"default_model,omitempty"`
	// ProblemKind is a problem's kind, task or environment, and Cause what an
	// environment problem came from (package problem; problem records). Both
	// are "" in a record from before qm kept them.
	ProblemKind string `json:"problem_kind,omitempty"`
	Cause       string `json:"cause,omitempty"`
	// Role is what qm up runs the session as: coordinator or worker (up
	// records).
	Role string `json:"role,omitempty"`
	// PRURL is the pull request under review (review records), as CanonicalPR
	// gives it; "" when the branch had none at the reviewed commit.
	PRURL string `json:"pr_url,omitempty"`
	// Started is when qm spawn review started the review (review records): the
	// Record is logged when it ends.
	Started time.Time `json:"started,omitzero"`
	// OffBranch: the range under review ends on a commit that is not on Branch
	// (review records), so qm report does not place the review by it. The round
	// limit counts it on Branch all the same.
	OffBranch bool `json:"off_branch,omitempty"`
	// MemoryBytes is the size of the project's memory file the reviewer's
	// prompt named (review records); 0 when it named none.
	MemoryBytes int `json:"memory_bytes,omitempty"`
}

// Asker asks Jev a set of typed questions about one state. A nil Asker means
// Jev is off (no key).
type Asker interface {
	Ask(ctx context.Context, state any, qs map[string]typesafe.Question) (map[string]typesafe.Answer, error)
}

// Gater runs the privacy gate over text before it leaves the machine.
type Gater interface {
	Gate(ctx context.Context, text string) (privacy.Result, error)
}
