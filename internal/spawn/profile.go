package spawn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/gitcmd"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// CoordinatorPlugin is the coordinator plugin's enabledPlugins key; it is off
// in every worker.
const CoordinatorPlugin = "qm-coordinator@quartermaster"

// Worker output caps (design 5.5).
const (
	bashMaxOutput     = "20000"
	fileReadMaxTokens = "12000"
)

// lspPlugins maps file extensions to a language and its official LSP plugin.
// The order breaks ties in the file count.
var lspPlugins = []struct {
	lang, plugin string
	exts         []string
}{
	{"go", "gopls-lsp", []string{".go"}},
	{"python", "pyright-lsp", []string{".py"}},
	{"typescript", "typescript-lsp", []string{".ts", ".tsx"}},
	{"php", "php-lsp", []string{".php"}},
}

// Install is where qm and its qm-worker plugin sit, found from qm's
// executable. Bin and Plugin come from one look, so they always describe the
// same keg: the running keg's bin and the plugin beside it, or, when a
// Homebrew-style opt link is verified to be that very keg, the link's paths,
// which survive an upgrade. Err is set when the executable could not be
// resolved (Bin and Plugin are then empty); Tried lists the plugin paths looked
// at.
type Install struct {
	// Exe is the running executable's path, in Bin: the file qm mcp-launch
	// runs from, whatever the file is called.
	Exe         string
	Bin, Plugin string
	Tried       []string
	Err         error
}

// Locate finds the install of the qm that is running. running is that
// executable's path with symlinks resolved, read once (paths.Executable); ""
// resolves invoked instead. invoked is the path qm was called by, "" when
// unknown; it is used only to infer the prefix of the opt link, which is then
// verified against running.
func Locate(invoked, running string) Install {
	var in Install
	if running == "" {
		if invoked == "" {
			return Install{Err: errors.New("no executable path")}
		}
		abs := invoked
		if !filepath.IsAbs(abs) {
			var err error
			if abs, err = filepath.Abs(abs); err != nil {
				return Install{Err: err}
			}
		}
		r, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return Install{Err: err}
		}
		running = r
		invoked = abs
	}
	dir := filepath.Dir(running)
	up := filepath.Dir(dir)
	in.Bin = dir
	in.Exe = running
	in.Tried = []string{
		filepath.Join(up, "share", "quartermaster", "plugins", "qm-worker"),
		filepath.Join(up, "plugins", "qm-worker"),
		filepath.Join(dir, "share", "quartermaster", "plugins", "qm-worker"),
	}
	for _, p := range in.Tried {
		if isDir(p) {
			in.Plugin = p
			break
		}
	}
	if in.Plugin != "" {
		if opt := stable(invoked, running, in.Plugin); opt != "" {
			in.Bin = filepath.Join(opt, "bin")
			in.Exe = filepath.Join(in.Bin, filepath.Base(running))
			in.Plugin = filepath.Join(opt, "share", "quartermaster", "plugins", "qm-worker")
		}
	}
	return in
}

// Launcher is what the launch line of a worker with MCP servers carries of
// this install: its executable, and the config file of this environment
// (absolute; "" when it cannot be told).
func (in Install) Launcher() route.Launcher {
	l := route.Launcher{Exe: in.Exe}
	if path, err := config.Path(); err == nil {
		if abs, err := filepath.Abs(path); err == nil {
			l.Config = abs
		}
	}
	return l
}

// PluginDir is the qm-worker plugin folder: QM_WORKER_PLUGIN when set, else
// the one found beside qm. The error lists the paths tried.
func (in Install) PluginDir() (string, error) {
	if p := os.Getenv("QM_WORKER_PLUGIN"); p != "" {
		if !isDir(p) {
			return "", fmt.Errorf("qm-worker plugin: QM_WORKER_PLUGIN %s is not a folder", p)
		}
		return p, nil
	}
	if in.Err != nil {
		return "", fmt.Errorf("qm-worker plugin: %w", in.Err)
	}
	if in.Plugin == "" {
		return "", fmt.Errorf("qm-worker plugin not found; tried %s (or set QM_WORKER_PLUGIN)", strings.Join(in.Tried, ", "))
	}
	return in.Plugin, nil
}

// WorkerPluginDir is Locate(exe, "").PluginDir(): the plugin folder for the
// executable exe.
func WorkerPluginDir(exe string) (string, error) {
	return Locate(exe, "").PluginDir()
}

// stable is <prefix>/opt/quartermaster when it is Homebrew's link to the very
// keg that is running, else "". The candidates are named by running
// (<prefix>/Cellar/quartermaster/<version>/bin/<name>) and by invoked, when
// that resolves to running too: <prefix>/bin/<name>, or
// <prefix>/opt/quartermaster/bin/<name>. A candidate holds when
//   - <opt>/bin resolves to the folder of running, the keg's own bin (so a
//     link to a shared bin never gets onto a worker's PATH),
//   - <opt>/bin/<name> resolves to running, and
//   - <opt>/share/quartermaster/plugins/qm-worker resolves to the same folder
//     as plugin.
func stable(invoked, running, plugin string) string {
	var opts []string
	if d := filepath.Dir(running); filepath.Base(d) == "bin" {
		name := filepath.Dir(filepath.Dir(d)) // <prefix>/Cellar/quartermaster
		if filepath.Base(name) == formula && filepath.Base(filepath.Dir(name)) == "Cellar" {
			opts = append(opts, filepath.Join(filepath.Dir(filepath.Dir(name)), "opt", formula))
		}
	}
	if invoked != "" {
		// Cleaned only after checking it still names running.
		if c := filepath.Clean(invoked); c == invoked || sameFile(c, running) {
			if d := filepath.Dir(c); filepath.Base(d) == "bin" {
				prefix := filepath.Dir(d)
				if filepath.Base(prefix) == formula && filepath.Base(filepath.Dir(prefix)) == "opt" {
					opts = append(opts, prefix) // called through the opt link
				} else {
					opts = append(opts, filepath.Join(prefix, "opt", formula))
				}
			}
		}
	}
	wantPlugin, err := filepath.EvalSymlinks(plugin)
	if err != nil {
		return ""
	}
	wantBin, err := filepath.EvalSymlinks(filepath.Dir(running))
	if err != nil {
		return ""
	}
	for _, opt := range opts {
		if gotBin, err := filepath.EvalSymlinks(filepath.Join(opt, "bin")); err != nil || gotBin != wantBin {
			continue
		}
		if !sameFile(filepath.Join(opt, "bin", filepath.Base(running)), running) {
			continue
		}
		if got, err := filepath.EvalSymlinks(filepath.Join(opt, "share", "quartermaster", "plugins", "qm-worker")); err != nil || got != wantPlugin {
			continue
		}
		return opt
	}
	return ""
}

// sameFile tells whether path resolves, through symlinks, to real.
func sameFile(path, real string) bool {
	r, err := filepath.EvalSymlinks(path)
	return err == nil && r == real
}

// formula is the Homebrew formula name: <prefix>/opt/<formula> is the link
// Homebrew keeps to the current version, which survives an upgrade.
const formula = "quartermaster"

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// EnabledPlugins reads enabledPlugins from the Claude Code settings a
// session in cwd, of repository repo, starts with: the user's settings.json,
// then the shared .claude/settings.json of the working folder, then the
// local .claude/settings.local.json where Claude Code reads it
// (settingsScopes), a later file overriding an earlier one. The repository
// top's shared file is read first as well, so that a plugin it names is
// switched off too. It maps a plugin key to whether it is on (true, or a
// list of versions). A missing file adds nothing; a file that is not
// regular is an error.
func EnabledPlugins(cwd, repo string) (map[string]bool, error) {
	dir, err := paths.ClaudeDir()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	files := []string{filepath.Join(dir, "settings.json")}
	sc := settingsScopes(cwd, repo)
	// The repository's shared file too: a plugin it enables is only switched
	// off for a worker in a sub-folder, which never loads it.
	var shared []string
	if repo != "" {
		shared = spellingsOf(repo)
	}
	for _, d := range append(shared, sc.shared...) {
		files = append(files, filepath.Join(d, ".claude", "settings.json"))
	}
	for _, d := range sc.local {
		files = append(files, filepath.Join(d, ".claude", "settings.local.json"))
	}
	for _, path := range slices.Compact(files) {
		if err := readEnabled(path, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// readEnabled adds the enabledPlugins of the settings file at path to out.
func readEnabled(path string, out map[string]bool) error {
	b, err := config.ReadRegular(path, config.MaxReadFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("claude settings: %w", err)
	}
	var s struct {
		EnabledPlugins map[string]json.RawMessage `json:"enabledPlugins"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("claude settings %s: %w", path, err)
	}
	for k, v := range s.EnabledPlugins {
		v = bytes.TrimSpace(v)
		out[k] = string(v) == "true" || bytes.HasPrefix(v, []byte("["))
	}
	return nil
}

// syncedPlugins lists the plugins claude.ai account sync brings in, as
// name@marketplace keys, from Claude Code's sync manifests
// (<claude dir>/plugins/synced/*/manifest.json). No manifest gives none.
func syncedPlugins() ([]string, error) {
	dir, err := paths.ClaudeDir()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "plugins", "synced", "*", "manifest.json"))
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("claude.ai plugin sync: %w", err)
		}
		var m struct {
			Plugins []struct {
				Name            string `json:"name"`
				MarketplaceName string `json:"marketplaceName"`
			} `json:"plugins"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("claude.ai plugin sync %s: %w", f, err)
		}
		for _, pl := range m.Plugins {
			if pl.Name != "" && pl.MarketplaceName != "" {
				seen[pl.Name+"@"+pl.MarketplaceName] = true
			}
		}
	}
	return sortedKeys(seen), nil
}

// OfficialMarketplace is the marketplace of Claude Code's official plugins,
// the LSP plugins among them.
const OfficialMarketplace = "claude-plugins-official"

// LSP is the official LSP plugin for a repository's main language.
type LSP struct {
	Lang   string // go, python, typescript, php; "" when none applies
	Plugin string // the plugin's name, such as gopls-lsp
	// Installed: Claude Code has the plugin installed for the repository,
	// so a worker can turn it on through enabledPlugins.
	Installed bool
}

// Key is the plugin's enabledPlugins key.
func (l LSP) Key() string { return l.Plugin + "@" + OfficialMarketplace }

// InstallCommand is what the user runs inside Claude Code to install it.
func (l LSP) InstallCommand() string { return "/plugin install " + l.Key() }

// LSPListNotRead ends the note of an LSP plugin not loaded because Claude
// Code's installed_plugins.json could not be read.
const LSPListNotRead = route.LSPListNotRead

// RepoLSP picks the LSP plugin by the most common language among the
// repository's tracked files and says whether it is installed. note says why
// no plugin is loaded ("" when one is).
func RepoLSP(repo string) (l LSP, note string) {
	out, err := gitcmd.Command(context.Background(), repo, "ls-files", "-z").Output()
	if err != nil {
		return LSP{}, "no LSP plugin: not a git repository"
	}
	counts := make([]int, len(lspPlugins))
	for _, f := range strings.Split(string(out), "\x00") {
		ext := strings.ToLower(filepath.Ext(f))
		for i, p := range lspPlugins {
			if slices.Contains(p.exts, ext) {
				counts[i]++
			}
		}
	}
	best := -1
	for i, n := range counts {
		if n > 0 && (best < 0 || n > counts[best]) {
			best = i
		}
	}
	if best < 0 {
		return LSP{}, "no LSP plugin: no Go, Python, TypeScript or PHP files"
	}
	l = LSP{Lang: lspPlugins[best].lang, Plugin: lspPlugins[best].plugin}
	installed, err := InstalledPlugins(repo)
	if err != nil {
		// The note goes into the decision's reasons, which hold no error text.
		return l, fmt.Sprintf("LSP plugin %s not loaded: %s", l.Plugin, LSPListNotRead)
	}
	if !installed[l.Key()] {
		return l, fmt.Sprintf("LSP plugin %s not loaded: not installed (inside Claude Code, run %s)", l.Plugin, l.InstallCommand())
	}
	l.Installed = true
	return l, ""
}

// InstalledPlugins reads Claude Code's installed_plugins.json: the plugin
// keys (name@marketplace) installed at user scope, or at a project or local
// scope for repo. Only the keys and scopes are read. A missing file gives
// none.
func InstalledPlugins(repo string) (map[string]bool, error) {
	path, err := paths.InstalledPluginsFile()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("installed plugins: %w", err)
	}
	var f struct {
		Plugins map[string][]struct {
			Scope       string `json:"scope"`
			ProjectPath string `json:"projectPath"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("installed plugins %s: %w", path, err)
	}
	out := map[string]bool{}
	for key, entries := range f.Plugins {
		for _, e := range entries {
			if e.Scope == "user" || (e.ProjectPath != "" && repo != "" && filepath.Clean(e.ProjectPath) == filepath.Clean(repo)) {
				out[key] = true
			}
		}
	}
	return out, nil
}

// autocompact is the compact window for a worker on model: the config's
// worker_window, else the default, else the Sonnet default.
func autocompact(cfg config.Config, model string) int {
	if n := cfg.WorkerWindow[model]; n > 0 {
		return n
	}
	def := config.Defaults().WorkerWindow
	if n := def[model]; n > 0 {
		return n
	}
	return def["sonnet"]
}

// BuildProfile builds the launch profile of a worker for decision d in repo
// (design 5.5): its compact window; the qm-worker plugin (workerDir); the
// repository's official LSP plugin, turned on through enabledPlugins when it
// is installed (QM_LSP is set only then); the plugins in the Claude Code
// settings (enabled, see EnabledPlugins) and the plugins claude.ai sync
// brings in, switched off except the config's worker.plugins and
// project_plugins[repo]; claude.ai sync itself switched off unless a kept
// plugin comes only from it (not enabled locally); the coordinator plugin
// off; the MCP servers of mcp (PlanMCP), named in the first note; and perm,
// the coordinator's permission flags. notes say what was left out and why.
func BuildProfile(d route.Decision, repo string, cfg config.Config, enabled map[string]bool, perm []string, workerDir string, mcp MCPPlan) (route.Profile, []string) {
	notes := []string{mcp.Note()}
	n := autocompact(cfg, d.Tier.Model)
	p := route.Profile{
		Autocompact: n,
		Model:       cfg.Models[d.Tier.Model],
		PluginsOn:   []string{"qm-worker"},
		PluginDirs:  []string{workerDir},
		MCP:         mcp.Servers,
		MCPAllow:    mcp.Allow,
		Env: map[string]string{
			"QM_ROLE":                "worker",
			"QM_AUTOCOMPACT":         strconv.Itoa(n),
			"BASH_MAX_OUTPUT_LENGTH": bashMaxOutput,
			readTokensEnv:            fileReadMaxTokens,
		},
		Permission: perm,
	}
	if p.Model != "" {
		notes = append(notes, fmt.Sprintf("model %s pinned to %s (the config's models)", d.Tier.Model, p.Model))
	}
	if len(mcp.Allow) > 0 {
		// The folder the connector guard checked, which the launch binds.
		p.Env[claudeConfigEnv] = mcp.ConfigDir
	}

	keep := append(slices.Clone(cfg.Worker.Plugins), cfg.ProjectPlugins[repo]...)
	l, note := RepoLSP(repo)
	if l.Installed {
		p.Env["QM_LSP"] = l.Lang
		keep = append(keep, l.Key())
	} else {
		notes = append(notes, note)
	}
	kept := func(key string) bool {
		name, _, _ := strings.Cut(key, "@")
		return slices.Contains(keep, key) || slices.Contains(keep, name)
	}
	synced, err := syncedPlugins()
	if err != nil {
		// In fixed words, for the log; Worker puts the error in Errors.
		notes = append(notes, "claude.ai plugins not read")
	}
	all := maps.Clone(enabled)
	if all == nil {
		all = map[string]bool{}
	}
	for _, key := range synced {
		if _, ok := all[key]; !ok {
			all[key] = true
		}
		// The sync stays on only for a kept plugin that comes from it alone:
		// one enabled in the local settings, or the installed LSP plugin,
		// loads without it.
		if kept(key) && !enabled[key] && key != l.Key() && !p.KeepClaudeAiPlugins {
			p.KeepClaudeAiPlugins = true
			notes = append(notes, "claude.ai plugin sync left on: "+key+" comes from it")
		}
	}

	on, off := map[string]bool{}, map[string]bool{CoordinatorPlugin: true}
	for key := range all {
		if key == CoordinatorPlugin {
			continue
		}
		if !kept(key) {
			off[key] = true
			continue
		}
		on[key] = true
	}
	for _, key := range keep {
		switch {
		case key == CoordinatorPlugin:
		case strings.Contains(key, "@"):
			on[key] = true
		case !hasName(all, key):
			notes = append(notes, fmt.Sprintf("worker plugin %s not loaded: not in the Claude Code settings (write it as name@marketplace)", key))
		}
	}
	p.PluginsOn = append(p.PluginsOn, sortedKeys(on)...)
	p.PluginsOff = sortedKeys(off)
	return p, notes
}

// hasName says whether a plugin key in enabled has the plugin name name.
func hasName(enabled map[string]bool, name string) bool {
	for k := range enabled {
		if n, _, _ := strings.Cut(k, "@"); n == name {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// scriptEnv is the order of the profile's variables in the launch script.
var scriptEnv = []string{"QM_AUTOCOMPACT", "QM_LSP", "QM_PROJECT_ID", "QM_WORKSPACE", "BASH_MAX_OUTPUT_LENGTH", readTokensEnv}

// spawnerPath is the PATH of the process that runs qm spawn: the
// coordinator's, with the user's login folders. Terminals such as agterm run
// a session's command with a bare PATH, so hooks in the user's settings
// (formatters, proxies) would not find their programs without it.
var spawnerPath = func() string { return os.Getenv("PATH") }

// LaunchScript is the /bin/sh script that starts the worker: PATH is qmDir,
// qm's own folder ("" for none), then the spawner's PATH, then the session's
// own; then cd to cwd, then exec
// claude on tier t with the profile's flags, named name, with the Claude
// session id sessionID ("" lets Claude pick one), and a first prompt that
// points to the file briefPath, the worker's task (workerPrompt), which the
// worker may read whole and without asking.
func LaunchScript(p route.Profile, t route.Tier, name, sessionID, cwd, briefPath, qmDir string) string {
	return launchScript(p, t, name, sessionID, cwd, briefFile{briefPath, briefPath}, qmDir)
}

// launchScript is LaunchScript for a brief that may not be copied yet.
func launchScript(p route.Profile, t route.Tier, name, sessionID, cwd string, brief briefFile, qmDir string) string {
	w := claudeLine(p, t, name, brief, qmDir)
	if sessionID != "" {
		w = append(w, "--session-id", sessionID)
	}
	return script(cwd, qmDir, w, workerPrompt(brief))
}

// ResumeScript is the /bin/sh script that resumes a worker's session
// sessionID (design 5.5): LaunchScript's script with --resume in place of
// --session-id, and no first prompt. The session's brief copy, when it is
// still there, stays readable: a worker that had no turn yet has only its
// prompt, which points to it.
func ResumeScript(p route.Profile, t route.Tier, name, sessionID, cwd, qmDir string) string {
	b := briefOf(sessionID)
	return script(cwd, qmDir, append(claudeLine(p, t, name, briefFile{b, b}, qmDir), "--resume", sessionID), "")
}

// PlainResumeScript is the /bin/sh script that resumes a hand-started
// worker's session sessionID (adopt design 4.3): the PATH and cd of
// LaunchScript, then exec env with env's variables of scriptEnv (in that
// order), claude with args as given, -n name and --resume sessionID. It sets
// no QM_ROLE: the worker keeps its own settings.
func PlainResumeScript(args []string, env map[string]string, name, sessionID, cwd, qmDir string) string {
	w := []string{"exec", "env"}
	for _, k := range scriptEnv {
		if v, ok := env[k]; ok && v != "" {
			w = append(w, k+"="+v)
		}
	}
	w = append(w, "claude")
	w = append(w, args...)
	w = append(w, "-n", name, "--resume", sessionID)
	return script(cwd, qmDir, w, "")
}

// quietEnv keeps a quiet worker's row unpainted: agterm's status hooks for
// Claude Code hand their status to the program AGTERM_STATUS_WRAPPER names, here
// true, which does nothing. AGTERM_SESSION_ID stays, since the worker's own qm
// (its launcher, qm up's adoption of its tab) and agtermctl read it. An
// agterm whose hooks no longer read the variable paints the row as before.
const quietEnv = "AGTERM_STATUS_WRAPPER=true"

// AttendedEnv is set to 1 in an attended worker's environment: one the owner
// asked for, whose questions to the owner go on the question list (#186). A
// quiet worker, and one started before 0.7.0, has it unset.
const AttendedEnv = "QM_ATTENDED"

// notifChannelKey and notifChannelOff are the Claude Code setting a quiet
// worker's --settings carries, which turns its terminal notifications off.
// The launch guard takes the key with this value only.
const (
	notifChannelKey = "preferredNotifChannel"
	notifChannelOff = "notifications_disabled"
)

// modelArg is the worker's --model: the id the config pinned the tier's
// model to (p.Model), else the routing name, which Claude Code resolves to
// its current version of that model. Both come back from the decision log at
// a restore, so neither is passed on unchecked: a pin that is no model id is
// dropped, and a tier that is no routing name starts on sonnet.
func modelArg(p route.Profile, t route.Tier) string {
	switch {
	case config.ValidModelID(p.Model):
		return p.Model
	case slices.Contains(policy.ModelNames, t.Model):
		return t.Model
	}
	return "sonnet"
}

// TierEnv names a worker's tier, model/effort, in its environment: its
// context-limit hook puts it on the worker's agterm row.
const TierEnv = "QM_TIER"

// tierName is the routing name of the model a worker starts on (modelArg).
func tierName(t route.Tier) string {
	if slices.Contains(policy.ModelNames, t.Model) {
		return t.Model
	}
	return "sonnet"
}

// compactEnv are Claude Code's variables that move a session's compaction:
// the first wins over --autocompact, the second sets the point inside the
// window. Inherited by a worker, either can compact it before its handoff
// note is due.
var compactEnv = []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"}

// claudeLine is a worker's command, unquoted: exec env without compactEnv
// and with the worker's variables, then claude on tier t with the profile's flags, named name, its
// task in the file brief (no path for none). A worker whose profile names a
// Claude Code folder (a connector worker's, the one its guard checked, kept
// when a restore drops the connector) is bound to it: the profile's
// CLAUDE_CONFIG_DIR, or the variable unset when that is "", so the
// terminal's own cannot point it to other settings. qmDir is the folder of
// the qm that runs qm mcp-launch for a worker with MCP servers ("" for
// PATH's); p.Launch names its executable and config file when it knows them.
func claudeLine(p route.Profile, t route.Tier, name string, brief briefFile, qmDir string) []string {
	w := []string{"exec", "env"}
	for _, k := range compactEnv {
		w = append(w, "-u", k)
	}
	if _, bound := p.Env[claudeConfigEnv]; bound || len(p.MCPAllow) > 0 {
		if d := p.Env[claudeConfigEnv]; d != "" {
			w = append(w, claudeConfigEnv+"="+d)
		} else {
			w = append(w, "-u", claudeConfigEnv)
		}
	}
	w = append(w, "QM_ROLE=worker", "QM_SESSION_NAME="+name, TierEnv+"="+tierName(t)+"/"+t.Effort)
	if p.Quiet {
		w = append(w, quietEnv)
	}
	if p.Attended {
		w = append(w, AttendedEnv+"=1")
	}
	env := p.Env
	if brief.path != "" {
		w = append(w, BriefEnv+"="+brief.path)
		env = withReadCap(env, brief.text)
	}
	for _, k := range scriptEnv {
		if v, ok := env[k]; ok && v != "" {
			w = append(w, k+"="+v)
		}
	}
	if len(p.MCP) > 0 {
		// The servers checked again, just before claude starts (GuardLaunch).
		w = append(w, launchWords(p.MCP, qmDir, p.Launch)...)
	}
	w = append(w, "claude")
	w = append(w, p.Permission...)
	w = append(w, "--model", modelArg(p, t), "--effort", t.Effort, "--autocompact", strconv.Itoa(p.Autocompact))
	// A worker given an account connector starts with an allowlist instead
	// (settingsJSON): the strict flag would drop the connector.
	if len(p.MCPAllow) == 0 {
		w = append(w, "--strict-mcp-config")
	}
	for _, f := range mcpFiles(p.MCP) {
		w = append(w, "--mcp-config", f)
	}
	w = append(w, "--settings", settingsJSON(p, brief.path))
	for _, d := range p.PluginDirs {
		w = append(w, "--plugin-dir", d)
	}
	return append(w, "-n", name)
}

// CoordinatorLaunch is what a qm up coordinator is started with.
type CoordinatorLaunch struct {
	Name, SessionID, Cwd, QMDir string
	ProjectID, Workspace        string // the qm up project and its workspace
	// HandoffPath is the file the coordinator writes its handoff note to
	// (QM_HANDOFF), <state>/handoff/<project id>/NAME.md; "" leaves
	// QM_HANDOFF out.
	HandoffPath string
	// PromptPath is the file the first prompt points to (a fresh
	// coordinator's summary); "" gives no prompt.
	PromptPath string
	Args       []string // the coordinator's own claude arguments
	// Resume resumes SessionID; otherwise a new session takes that id.
	Resume bool
	// IgnoreShells sets AGTERM_CLAUDE_IGNORE_SHELLS=1: agterm's status hook
	// then does not count the background shells (a coordinator's qm watch
	// runs in one) as work. A running subagent still counts. Without it the
	// variable is unset.
	IgnoreShells bool
}

// ignoreShellsEnv tells agterm's status hook to leave background shells out.
const ignoreShellsEnv = "AGTERM_CLAUDE_IGNORE_SHELLS"

// CoordinatorScript is the /bin/sh script that starts or resumes a qm up
// coordinator (design 5.5): the PATH and cd of LaunchScript, then exec claude
// with the project, workspace, session name, handoff note file and, when
// asked (IgnoreShells; else unset), agterm's variable in its environment, the coordinator's own arguments, -n NAME, and --resume ID or
// --session-id ID; then a prompt that points to the prompt file when there is
// one (coordinatorPrompt), readable without asking unless the arguments name
// settings of their own. An empty
// session id, or a name that is not a plain file name, is an error.
func CoordinatorScript(c CoordinatorLaunch) (string, error) {
	switch {
	case c.SessionID == "":
		return "", errors.New("coordinator script: no session id")
	case c.Name == "" || c.Name == "." || c.Name == ".." || filepath.Base(c.Name) != c.Name:
		return "", fmt.Errorf("coordinator script: name %q is not a plain file name", c.Name)
	}
	w := []string{"exec", "env"}
	if !c.IgnoreShells {
		// An inherited value, of qm's caller or a tmux server, is not passed on.
		w = append(w, "-u", ignoreShellsEnv)
	}
	w = append(w, "QM_PROJECT_ID="+c.ProjectID, "QM_WORKSPACE="+c.Workspace, "QM_SESSION_NAME="+c.Name)
	if c.IgnoreShells {
		w = append(w, ignoreShellsEnv+"=1")
	}
	if c.HandoffPath != "" {
		w = append(w, "QM_HANDOFF="+c.HandoffPath)
	}
	prompt, readable := "", c.PromptPath
	if readable != "" {
		prompt = coordinatorPrompt(briefFile{readable, readable})
	} else if c.Resume {
		// The file the resumed session was pointed to: it may have had no turn.
		readable = briefOf(c.SessionID)
	}
	w = append(w, "claude")
	w = append(w, c.Args...)
	if readable != "" && !slices.ContainsFunc(c.Args, func(a string) bool { return a == "--settings" || strings.HasPrefix(a, "--settings=") }) {
		b, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": readRules(readable)}}) // always encodes
		w = append(w, "--settings", string(b))
	}
	w = append(w, "-n", c.Name)
	if c.Resume {
		w = append(w, "--resume", c.SessionID)
	} else {
		w = append(w, "--session-id", c.SessionID)
	}
	return script(c.Cwd, c.QMDir, w, prompt), nil
}

// script is a /bin/sh launch script: PATH is qmDir ("" for none), then the
// spawner's PATH, then the session's own; then cd to cwd, then the command
// words w, each quoted, followed by prompt ("" for none) as one argument that
// starts with a newline.
func script(cwd, qmDir string, w []string, prompt string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	var dirs []string
	if qmDir != "" {
		dirs = append(dirs, qmDir)
	}
	if sp := spawnerPath(); sp != "" {
		dirs = append(dirs, sp)
	}
	if len(dirs) > 0 {
		fmt.Fprintf(&b, "PATH=%s:\"$PATH\"\nexport PATH\n", launch.Quote(strings.Join(dirs, ":")))
	}
	fmt.Fprintf(&b, "cd %s || exit 1\n", launch.Quote(cwd))
	q := make([]string, len(w))
	for i, s := range w {
		q[i] = launch.Quote(s)
	}
	b.WriteString(strings.Join(q, " "))
	if prompt != "" {
		b.WriteString(" " + quotePrompt(prompt))
	}
	b.WriteString("\n")
	return b.String()
}

// settingsJSON is the --settings value: enabledPlugins with the profile's
// marketplace plugins on and the rest of the user's plugins off, and
// claude.ai plugin sync off unless the profile keeps it, and the file brief
// ("" for none) readable without asking; for a worker given a connector, its
// allowlist (allowedMcpServers).
func settingsJSON(p route.Profile, brief string) string {
	enabled := map[string]bool{}
	for _, k := range p.PluginsOn {
		if strings.Contains(k, "@") {
			enabled[k] = true
		}
	}
	for _, k := range p.PluginsOff {
		enabled[k] = false
	}
	s := map[string]any{"enabledPlugins": enabled}
	if len(p.MCPAllow) > 0 {
		s["allowedMcpServers"] = p.MCPAllow
	}
	if !p.KeepClaudeAiPlugins {
		s["syncClaudeAiPlugins"] = false
	}
	if p.Quiet {
		s[notifChannelKey] = notifChannelOff
	}
	if rules := readRules(brief); len(rules) > 0 {
		s["permissions"] = map[string]any{"allow": rules}
	}
	b, _ := json.Marshal(s) // maps of bools and strings always encode
	return string(b)
}
