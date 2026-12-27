// Package config loads and saves the user config,
// $XDG_CONFIG_HOME/quartermaster/config.json.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
)

// KeyEnv is the environment variable that holds the TypeSafe API key.
const KeyEnv = "TYPESAFE_API_KEY"

// Pseudonym replaces a client name matching Pattern with Replace.
type Pseudonym struct {
	Pattern string `json:"pattern"`
	Replace string `json:"replace"`
}

// expr is the expression a pseudonym's pattern is matched with: the pattern
// as a regular expression, without case, or as plain text when it does not
// compile, so a typo never leaves the name in place.
func (p Pseudonym) expr() string {
	if _, err := regexp.Compile("(?i)" + p.Pattern); err != nil {
		return "(?i)" + regexp.QuoteMeta(p.Pattern)
	}
	return "(?i)" + p.Pattern
}

// Regexp is the matcher for the pseudonym's pattern (see expr). It prefers
// the longest match at each place, so the longest spelling wins and a
// pattern that can also match empty text still matches the name.
func (p Pseudonym) Regexp() *regexp.Regexp {
	re := regexp.MustCompile(p.expr())
	re.Longest()
	return re
}

// Check reports a pseudonym that cannot work: an empty replacement, which
// would delete the name, or a pattern that can match empty text. Its message
// never repeats the pattern, which holds a client name.
func (p Pseudonym) Check() error {
	if p.Replace == "" {
		return errors.New("replace is empty; set the pseudonym the client name becomes")
	}
	re, err := syntax.Parse(p.expr(), syntax.Perl)
	if err != nil {
		return errors.New("pattern does not parse")
	}
	if matchesEmpty(re) {
		return errors.New("pattern matches empty text; it must match at least one character")
	}
	return nil
}

// matchesEmpty reports whether re can match empty text somewhere: an
// assertion such as ^ or \b counts as able to hold.
func matchesEmpty(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText,
		syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpStar, syntax.OpQuest:
		return true
	case syntax.OpLiteral:
		return len(re.Rune) == 0
	case syntax.OpCapture, syntax.OpPlus:
		return matchesEmpty(re.Sub[0])
	case syntax.OpRepeat:
		return re.Min == 0 || matchesEmpty(re.Sub[0])
	case syntax.OpConcat:
		return !slices.ContainsFunc(re.Sub, func(s *syntax.Regexp) bool { return !matchesEmpty(s) })
	case syntax.OpAlternate:
		return slices.ContainsFunc(re.Sub, matchesEmpty)
	}
	return false
}

// Config is the user config.
type Config struct {
	Privacy struct {
		Clients    []Pseudonym `json:"clients"`
		LocalModel string      `json:"local_model"`
	} `json:"privacy"`
	// Worker configures workers. HandoffPercent is the share of its compact
	// window at which a worker is told to hand off; nil (left out) means the
	// default, 85.
	Worker struct {
		Plugins        []string `json:"plugins"`
		HandoffPercent *int     `json:"handoff_percent,omitempty"`
		// NamePrefix is what qm spawn worker puts in front of a worker's name:
		// "auto" (nil, left out, means the same) is the project's workspace name,
		// "" is nothing; project_name_prefix overrides it per project. Read it
		// with NamePrefixMode.
		NamePrefix *string `json:"name_prefix,omitempty"`
		// Quiet is whether a worker qm spawn worker starts in agterm is quiet
		// (its row not painted by agterm's status hooks, no terminal
		// notification, its count cleared by qm watch) unless it is spawned
		// --attended; false makes every worker attended unless spawned
		// --quiet. nil (left out) means quiet. Read it with WorkerQuiet.
		Quiet *bool `json:"quiet,omitempty"`
		// HandoffWarning is whether qm spawn worker and qm route worker say
		// when a worker is likely to hand off to a successor (route.HandoffSignal)
		// and the decision log records it; false says and records nothing. nil
		// (left out) means on. Read it with HandoffWarning.
		HandoffWarning *bool `json:"handoff_warning,omitempty"`
		// InfoLine puts one line under a worker's row in agterm: its tier and
		// the share of its compact window in use. nil (left out) means on.
		// Read it with WorkerInfoLine.
		InfoLine *bool `json:"info_line,omitempty"`
		// ScratchCleanup empties a finished worker's scratchpad folders
		// with it (qm up done, qm finish). nil (left out) means on. Read it with
		// ScratchCleanup.
		ScratchCleanup *bool `json:"scratch_cleanup,omitempty"`
	} `json:"worker"`
	// Rules maps a rule name to on|note|off; a rule not listed is on.
	Rules          map[string]string   `json:"rules"`
	ProjectPlugins map[string][]string `json:"project_plugins"`
	// ProjectMCP maps a repository's folder to the MCP config file every
	// worker of it gets.
	ProjectMCP map[string]string `json:"project_mcp"`
	// MCP is the catalogue of MCP servers a worker can be given by name
	// (qm spawn worker --mcp NAME): see MCPServer.
	MCP map[string]MCPServer `json:"mcp"`
	// ProjectNamePrefix maps a repository's folder to the prefix of its
	// workers' names ("" for none), over worker.name_prefix.
	ProjectNamePrefix map[string]string `json:"project_name_prefix"`
	ReadBudget        int               `json:"read_budget"`
	WorkerWindow      map[string]int    `json:"worker_window"`
	// Models pins a routing name (fable, haiku, opus, sonnet) to a model id
	// for workers and Claude reviewers; a name it lacks is passed as it is.
	Models      map[string]string `json:"models"`
	TypeSafeKey string            `json:"typesafe_api_key,omitempty"`
	Launcher    string            `json:"launcher"`
	// Report configures qm report. WorkerMarkers are extra regexes (case
	// insensitive, multiline) that mark a session whose first prompt matches as
	// a worker, next to the built-in worker-brief markers.
	Report struct {
		WorkerMarkers []string `json:"worker_markers"`
	} `json:"report"`
	Notify []string `json:"notify"`
	// Up configures qm up. ClaudeArgs are a new project's coordinator claude
	// arguments when qm up is given none after "--" (its permission flag,
	// say). CoordinatorTab is where qm up starts a coordinator: "new" (a new
	// tab, the default) or "here" (the tab qm up runs in); see CoordinatorTab.
	// CoordinatorModel and CoordinatorFallback are the model, and the model to
	// fall back to, of a coordinator that starts from scratch; nil (left out)
	// means the default; see the methods of those names. IgnoreShells starts
	// an agterm coordinator with agterm told to leave background shells out
	// of its status; nil (left out) means on. Read it with UpIgnoreShells.
	// Projection is whether qm keeps a sidebar list of the project's sessions
	// in agterm (qm focus); nil (left out) means yes. Read it with
	// UpProjection. Confirm is whether qm up and qm down ask before they act;
	// nil (left out) means yes. Read it with UpConfirm.
	Up struct {
		ClaudeArgs          []string `json:"claude_args"`
		CoordinatorTab      string   `json:"coordinator_tab"`
		CoordinatorModel    *string  `json:"coordinator_model,omitempty"`
		CoordinatorFallback *string  `json:"coordinator_fallback,omitempty"`
		IgnoreShells        *bool    `json:"ignore_shells,omitempty"`
		Projection          *bool    `json:"projection,omitempty"`
		Confirm             *bool    `json:"confirm,omitempty"`
	} `json:"up"`
	// Watch configures qm watch. SilentMinutes is how long a worker's
	// transcript goes unwritten before it counts as silent; nil (left out)
	// means the default, 10. CheckinMinutes is how long a watch with no event
	// waits before it checks in with the coordinator (0: never); nil means the
	// default, 15. WaitingMinutes is how long a worker may wait on a task of its
	// own before the watch reports the wait (0: no bound); nil means 60.
	// DoneReminderMinutes is how long a worker stays stopped and reported
	// before the watch names the command that closes it (0: never); nil means
	// 30.
	Watch struct {
		SilentMinutes       *int64 `json:"silent_minutes,omitempty"`
		CheckinMinutes      *int64 `json:"checkin_minutes,omitempty"`
		WaitingMinutes      *int64 `json:"waiting_minutes,omitempty"`
		DoneReminderMinutes *int64 `json:"done_reminder_minutes,omitempty"`
	} `json:"watch"`
	// Clean configures qm clean. ReviewsDays is the age in days from which a
	// finished review's folder goes (0: never); nil (left out) means the
	// default, 30. Read it with ReviewsDays.
	Clean struct {
		ReviewsDays *int `json:"reviews_days,omitempty"`
	} `json:"clean"`
	// Review configures qm spawn review. RoundLimit is the last review round
	// of a branch that runs without the coordinator's go (0: no limit); nil
	// (left out) means the default, 3. Read it with RoundLimit. Memory is
	// whether a reviewer is handed what the project's memory (lorebook) says
	// about the changed files; nil means yes. Read it with ReviewMemory.
	Review struct {
		RoundLimit *int  `json:"round_limit,omitempty"`
		Memory     *bool `json:"memory,omitempty"`
	} `json:"review"`
	// Codex configures the use of Codex. UsageRead is whether qm asks it for
	// its usage (codex app-server); nil (left out) means yes.
	Codex struct {
		UsageRead *bool `json:"usage_read,omitempty"`
	} `json:"codex"`
	// Tint holds the sidebar colours of agterm tabs, by role (coordinator,
	// worker) and by what a worker needs (stopped, silent, gone). A key left
	// out (nil) means the default; an empty string means no colour. Read it
	// with Tints.
	Tint struct {
		Coordinator *string `json:"coordinator,omitempty"`
		Worker      *string `json:"worker,omitempty"`
		Stopped     *string `json:"stopped,omitempty"`
		Silent      *string `json:"silent,omitempty"`
		Gone        *string `json:"gone,omitempty"`
	} `json:"tint"`
}

// CodexUsageRead is codex.usage_read: on unless it is false.
func (c Config) CodexUsageRead() bool { return c.Codex.UsageRead == nil || *c.Codex.UsageRead }

// UpProjection is up.projection: on unless it is false.
func (c Config) UpProjection() bool { return c.Up.Projection == nil || *c.Up.Projection }

// UpConfirm is up.confirm: on unless it is false.
func (c Config) UpConfirm() bool { return c.Up.Confirm == nil || *c.Up.Confirm }

// WorkerQuiet is worker.quiet: on unless it is false.
func (c Config) WorkerQuiet() bool { return c.Worker.Quiet == nil || *c.Worker.Quiet }

// HandoffWarning is worker.handoff_warning: on unless it is false.
func (c Config) HandoffWarning() bool {
	return c.Worker.HandoffWarning == nil || *c.Worker.HandoffWarning
}

// WorkerInfoLine is worker.info_line: on unless it is false.
func (c Config) WorkerInfoLine() bool { return c.Worker.InfoLine == nil || *c.Worker.InfoLine }

// ScratchCleanup is worker.scratch_cleanup: on unless it is false.
func (c Config) ScratchCleanup() bool {
	return c.Worker.ScratchCleanup == nil || *c.Worker.ScratchCleanup
}

// UpIgnoreShells is up.ignore_shells: on unless it is false.
func (c Config) UpIgnoreShells() bool { return c.Up.IgnoreShells == nil || *c.Up.IgnoreShells }

// Defaults is the config used when there is no file; a file overrides only
// the fields it sets.
func Defaults() Config {
	var c Config
	c.Privacy.Clients = []Pseudonym{}
	c.Privacy.LocalModel = "auto"
	c.Worker.Plugins = []string{}
	c.Rules = map[string]string{}
	c.ProjectPlugins = map[string][]string{}
	c.ProjectMCP = map[string]string{}
	c.MCP = map[string]MCPServer{}
	c.ProjectNamePrefix = map[string]string{}
	c.ReadBudget = 8
	c.WorkerWindow = map[string]int{"sonnet": 250000, "opus": 400000, "fable": 400000}
	c.Models = map[string]string{}
	c.Launcher = "auto"
	c.Report.WorkerMarkers = []string{}
	c.Notify = []string{}
	c.Up.ClaudeArgs = []string{}
	return c
}

// Path is the config file's path.
func Path() (string, error) {
	d, err := paths.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.json"), nil
}

// Load reads the config file over the defaults; a missing file gives the
// defaults. A file that does not parse gives the defaults with the error; one
// that parses but holds an invalid entry is returned as read with the error,
// so a caller that runs on after the error (the hooks) still redacts every
// client name and keeps the local-model setting.
func Load() (Config, error) {
	path, err := Path()
	if err != nil {
		return Defaults(), fmt.Errorf("load config: %w", err)
	}
	return LoadFrom(path)
}

// LoadFrom is Load for the config file at path, not the one of this
// environment.
func LoadFrom(path string) (Config, error) {
	c := Defaults()
	b, err := ReadRegular(path, MaxReadFile)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("read config: %w", err)
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return Defaults(), fmt.Errorf("parse config %s: %w", path, err)
	}
	fillNil(&c)
	var bad []error
	for i, p := range c.Privacy.Clients {
		if err := p.Check(); err != nil {
			bad = append(bad, fmt.Errorf("privacy.clients[%d]: %w", i, err))
		}
	}
	if err := c.CheckMCP(); err != nil {
		bad = append(bad, err)
	}
	if len(bad) > 0 {
		return c, fmt.Errorf("config %s: %w", path, errors.Join(bad...))
	}
	return c, nil
}

// fillNil puts the defaults back where the file wrote null: a null map or
// list must not wipe a default (worker_window, say) or leave a nil to write.
func fillNil(c *Config) {
	d := Defaults()
	if c.Privacy.Clients == nil {
		c.Privacy.Clients = d.Privacy.Clients
	}
	if c.Worker.Plugins == nil {
		c.Worker.Plugins = d.Worker.Plugins
	}
	if c.Rules == nil {
		c.Rules = d.Rules
	}
	if c.ProjectPlugins == nil {
		c.ProjectPlugins = d.ProjectPlugins
	}
	if c.ProjectMCP == nil {
		c.ProjectMCP = d.ProjectMCP
	}
	if c.MCP == nil {
		c.MCP = d.MCP
	}
	if c.ProjectNamePrefix == nil {
		c.ProjectNamePrefix = d.ProjectNamePrefix
	}
	if c.WorkerWindow == nil {
		c.WorkerWindow = d.WorkerWindow
	}
	if c.Models == nil {
		c.Models = d.Models
	}
	if c.Report.WorkerMarkers == nil {
		c.Report.WorkerMarkers = d.Report.WorkerMarkers
	}
	if c.Notify == nil {
		c.Notify = d.Notify
	}
	if c.Up.ClaudeArgs == nil {
		c.Up.ClaudeArgs = d.Up.ClaudeArgs
	}
}

// Save writes the config atomically: a 0600 file in a 0700 folder.
func Save(c Config) error {
	path, err := Path()
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	if err := writeAtomic(path, append(b, '\n')); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

// writeAtomic writes data to a 0600 temporary file next to path, then renames
// it over path, so a reader sees the old file or the new one, never half.
func writeAtomic(path string, data []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Chmod(0o600); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Key is the TypeSafe API key: the environment first, then the file.
func (c Config) Key() string {
	if k := os.Getenv(KeyEnv); k != "" {
		return k
	}
	return c.TypeSafeKey
}

// NamePrefixMode is worker.name_prefix: "auto" when unset, "" for no prefix.
// Any other value is the caller's to refuse, naming the key.
func (c Config) NamePrefixMode() string {
	if c.Worker.NamePrefix == nil {
		return "auto"
	}
	return *c.Worker.NamePrefix
}

// DefaultHandoffPercent is worker.handoff_percent when it is unset.
const DefaultHandoffPercent = 85

// ReviewMemory is review.memory: on unless it is false.
func (c Config) ReviewMemory() bool { return c.Review.Memory == nil || *c.Review.Memory }

// DefaultReviewsDays is clean.reviews_days when it is unset, and
// maxReviewsDays the most it may be: a date further back would not hold.
const (
	DefaultReviewsDays = 30
	maxReviewsDays     = 36500
)

// ReviewsDays is clean.reviews_days: the age in days from which qm clean
// removes a finished review's folder, 30 when unset, 0 for never. A value
// that is no such number is an error, returned with 0, so nothing goes.
func (c Config) ReviewsDays() (int, error) {
	n := c.Clean.ReviewsDays
	switch {
	case n == nil:
		return DefaultReviewsDays, nil
	case *n < 0 || *n > maxReviewsDays:
		return 0, fmt.Errorf("clean.reviews_days is %d; it must be a whole number from 0 (no review folder is removed) to %d", *n, maxReviewsDays)
	}
	return *n, nil
}

// DefaultRoundLimit is review.round_limit when it is unset.
const DefaultRoundLimit = 3

// RoundLimit is review.round_limit: the last review round of a branch that
// runs without the coordinator's go, 3 when unset, 0 for no limit. A
// negative value is an error, returned with the default, so the limit holds.
func (c Config) RoundLimit() (int, error) {
	n := c.Review.RoundLimit
	switch {
	case n == nil:
		return DefaultRoundLimit, nil
	case *n < 0:
		return DefaultRoundLimit, fmt.Errorf("review.round_limit is %d; it must be a whole number of at least 0 (0 means no limit)", *n)
	}
	return *n, nil
}

// HandoffShare is the share of a worker's compact window at which the
// context-limit rule tells it to hand off: worker.handoff_percent as a
// fraction, 0.85 when unset. A value outside 1 to 99 is an error, returned
// with the default share, so the rule goes on with it.
func (c Config) HandoffShare() (float64, error) {
	p := c.Worker.HandoffPercent
	switch {
	case p == nil:
		return DefaultHandoffPercent / 100.0, nil
	case *p < 1 || *p > 99:
		return DefaultHandoffPercent / 100.0, fmt.Errorf("worker.handoff_percent is %d; it must be a whole number from 1 to 99", *p)
	}
	return float64(*p) / 100, nil
}

// SilentThreshold is qm watch's silence threshold: watch.silent_minutes,
// 10 minutes when unset; an error for a value below 1.
func (c Config) SilentThreshold() (time.Duration, error) {
	m := c.Watch.SilentMinutes
	switch {
	case m == nil:
		return 10 * time.Minute, nil
	case *m < 1 || *m > int64(math.MaxInt64/int64(time.Minute)):
		return 0, fmt.Errorf("watch.silent_minutes is %d; it must be a whole number from 1 to %d", *m, int64(math.MaxInt64/int64(time.Minute)))
	}
	return time.Duration(*m) * time.Minute, nil
}

// CheckinInterval is how long a watch with no event waits before it checks in:
// watch.checkin_minutes, 15 minutes when unset, 0 for no check-in; an error
// for a negative value.
func (c Config) CheckinInterval() (time.Duration, error) {
	m := c.Watch.CheckinMinutes
	switch {
	case m == nil:
		return 15 * time.Minute, nil
	case *m < 0 || *m > int64(math.MaxInt64/int64(time.Minute)):
		return 0, fmt.Errorf("watch.checkin_minutes is %d; it must be a whole number from 0 (no check-in) to %d", *m, int64(math.MaxInt64/int64(time.Minute)))
	}
	return time.Duration(*m) * time.Minute, nil
}

// WaitingThreshold is how long a worker may wait on a task of its own before a
// watch reports the wait: watch.waiting_minutes, 60 minutes when unset, 0 for
// no bound; an error for a negative value.
func (c Config) WaitingThreshold() (time.Duration, error) {
	return c.watchMinutes("waiting_minutes", c.Watch.WaitingMinutes, 60)
}

// DoneReminder is how long a worker stays stopped and reported before a watch
// names the command that closes it: watch.done_reminder_minutes, 30 minutes
// when unset, 0 for never; an error for a negative value.
func (c Config) DoneReminder() (time.Duration, error) {
	return c.watchMinutes("done_reminder_minutes", c.Watch.DoneReminderMinutes, 30)
}

// watchMinutes is a watch.* setting in whole minutes from 0 (off), def when
// unset.
func (c Config) watchMinutes(key string, m *int64, def int64) (time.Duration, error) {
	switch {
	case m == nil:
		return time.Duration(def) * time.Minute, nil
	case *m < 0 || *m > int64(math.MaxInt64/int64(time.Minute)):
		return 0, fmt.Errorf("watch.%s is %d; it must be a whole number from 0 (off) to %d", key, *m, int64(math.MaxInt64/int64(time.Minute)))
	}
	return time.Duration(*m) * time.Minute, nil
}

// ValidateWatch checks every watch.* setting: the first one that is wrong is
// the error. qm watch does not start with such a config, so whoever relies on
// a running watch (the watch gate) checks the same.
func (c Config) ValidateWatch() error {
	for _, check := range []func() (time.Duration, error){c.SilentThreshold, c.CheckinInterval, c.WaitingThreshold, c.DoneReminder} {
		if _, err := check(); err != nil {
			return err
		}
	}
	return nil
}

// CoordinatorTab is up.coordinator_tab: "here" or "new"; unset or empty is
// "new". Any other value is an error.
func (c Config) CoordinatorTab() (string, error) {
	switch c.Up.CoordinatorTab {
	case "", "new":
		return "new", nil
	case "here":
		return "here", nil
	}
	return "", fmt.Errorf("up.coordinator_tab is %q; it must be %q or %q", c.Up.CoordinatorTab, "new", "here")
}

// CoordinatorModel is the model a coordinator started from scratch gets:
// up.coordinator_model, "fable" when unset, "" for none. A value that is not
// a name routing uses is an error, returned with the default, so qm up goes
// on with it.
func (c Config) CoordinatorModel() (string, error) {
	return modelName("up.coordinator_model", c.Up.CoordinatorModel, "fable")
}

// CoordinatorFallback is the model that coordinator falls back to:
// up.coordinator_fallback, "opus" when unset, read as CoordinatorModel is.
func (c Config) CoordinatorFallback() (string, error) {
	return modelName("up.coordinator_fallback", c.Up.CoordinatorFallback, "opus")
}

func modelName(key string, set *string, def string) (string, error) {
	if set == nil {
		return def, nil
	}
	value := *set
	if slices.Contains(policy.ModelNames, value) || value == "" {
		return value, nil
	}
	return def, fmt.Errorf("%s is %q; it must be one of %s, or \"\"; it is read as the default, %q", key, value,
		strings.Join(policy.ModelNames, ", "), def)
}

// ModelID is what qm passes to claude --model for the routing name: the id
// models pins it to, else the name itself, which Claude Code resolves to its
// current version of that model.
func (c Config) ModelID(name string) string {
	if id := c.Models[name]; id != "" {
		return id
	}
	return name
}

// modelIDForm is the form of a model id: a Claude model id
// (claude-opus-5-5), a provider's (us.anthropic.claude-opus-5-5, an ARN), or
// one of those or a Claude Code alias with a bracketed suffix (opus[1m]). It
// starts with a letter or a digit, so it is never read as an option of
// claude, and holds no space or line end.
var modelIDForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]*(\[[A-Za-z0-9]+\])?$`)

// ValidModelID says whether id has the form of a model id (modelIDForm). What
// qm reads back from disk (a launch profile, a review job) is checked with it
// before it goes on a command line.
func ValidModelID(id string) bool { return modelIDForm.MatchString(id) }

// ValidateModels checks models: its keys are routing's names, its values
// model ids. The first one that is wrong is the error. The commands that
// start a worker or a reviewer do not start one with such a config: a pin
// that is silently dropped would start it on another model.
func (c Config) ValidateModels() error {
	for _, name := range slices.Sorted(maps.Keys(c.Models)) {
		if !slices.Contains(policy.ModelNames, name) {
			return fmt.Errorf("models has %q; its keys are %s", name, strings.Join(policy.ModelNames, ", "))
		}
		if id := c.Models[name]; !ValidModelID(id) {
			return fmt.Errorf("models.%s is %q; it must be a model id, such as claude-%s-5-5 (leave the key out to follow Claude Code's current %s)", name, id, name, name)
		}
	}
	return nil
}

// Tints are the colours qm gives agterm tabs: a colour name agterm accepts, or
// "#rrggbb", in lower case; "" is no colour. Where the colour shows (icon,
// name) is not configurable: see launch.CoordinatorTint, launch.WorkerTint
// and launch.AttentionTint.
type Tints struct {
	Coordinator, Worker, Stopped, Silent, Gone string
}

// DefaultTints is the palette used when tint.* is unset: the coordinator
// purple, workers teal; a worker that stopped orange, one that went silent
// yellow, one that is gone red.
var DefaultTints = Tints{Coordinator: "purple", Worker: "teal", Stopped: "orange", Silent: "yellow", Gone: "red"}

// tintNames are the colour names agtermctl session tint accepts.
var tintNames = []string{"red", "orange", "yellow", "green", "blue", "purple", "gray", "teal", "pink", "brown", "indigo", "mint"}

var tintHex = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// NormTint checks a colour and returns it in lower case without spaces:
// "" (no colour), a name agterm accepts, or #rrggbb. agterm folds case and
// reports a colour back in lower case, so the lower-case form is the one qm
// compares and remembers.
func NormTint(color string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(color))
	if c == "" || tintHex.MatchString(c) || slices.Contains(tintNames, c) {
		return c, nil
	}
	return "", fmt.Errorf("%q is not a colour: use %s, a #rrggbb colour, or %q for none", color, strings.Join(tintNames, ", "), "")
}

// Tints is the configured palette. A colour that is not valid falls back to
// its default and is named in the error, which joins one error per bad key,
// so the launch goes on with the rest; a key left out is its default and ""
// is no colour.
func (c Config) Tints() (Tints, error) {
	out := DefaultTints
	var bad []error
	for _, k := range []struct {
		key string
		set *string
		dst *string
	}{
		{"tint.coordinator", c.Tint.Coordinator, &out.Coordinator},
		{"tint.worker", c.Tint.Worker, &out.Worker},
		{"tint.stopped", c.Tint.Stopped, &out.Stopped},
		{"tint.silent", c.Tint.Silent, &out.Silent},
		{"tint.gone", c.Tint.Gone, &out.Gone},
	} {
		if k.set == nil {
			continue
		}
		v, err := NormTint(*k.set)
		if err != nil {
			bad = append(bad, fmt.Errorf("%s: %w", k.key, err))
			continue
		}
		*k.dst = v
	}
	return out, errors.Join(bad...)
}

// Rule is a rule's switch: on, note or off. A rule not in the file is on.
func (c Config) Rule(name string) string {
	if v, ok := c.Rules[name]; ok && v != "" {
		return v
	}
	return "on"
}
