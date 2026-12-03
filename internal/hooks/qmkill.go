package hooks

import (
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// qmKillReason is what a refused coordinator reads.
const qmKillReason = "Do not end qm's processes or Claude sessions by a pattern or a name, which reaches other projects' too: stop it with the tool that started it (TaskStop for a background command) or by its recorded process id; `qm watch` ends by itself."

// qmKillGate refuses, in a project's coordinator, a pattern kill that can end
// qm's processes or Claude sessions, its sub-agents' calls included. Any other
// session is the owner's or a worker's (pattern-kill). It is never softened to
// a note, like pattern-kill.
func qmKillGate(c *call) (result, error) {
	cmd, _ := c.in.ToolInput["command"].(string)
	if c.in.ToolName != "Bash" || !qmKill(cmd) {
		return result{}, nil // most calls: no project is read
	}
	_, ok, err := coordinatedProject(c.in)
	if !ok {
		return result{}, err // an error is logged and lets the command through
	}
	return result{deny: qmKillReason}, nil
}

// qmKill tells whether a command ends processes by a pattern or a name that
// can pick qm's processes or Claude sessions: a pkill or killall of one, or a
// kill fed by a search for one (pgrep, pidof, ps -C, or ps filtered by grep or
// awk). It reads the command as patternKill does, with the same limits. What
// it cannot read (a variable, a substitution, names piped into xargs) passes
// unless its text names qm or claude: a guard rail, not a sandbox.
func qmKill(cmd string) bool {
	listed := psWord.MatchString(cmd)
	return aim{
		finds:  func(w []string) bool { return picksOurPids(w, listed) },
		ends:   endsOurs,
		probes: true,
	}.killedBy(cmd)
}

// ourNames are the process names of qm and Claude Code.
var ourNames = []string{"qm", "claude"}

// ourLines are the command lines of qm's processes and Claude sessions in
// their plain parts: what tells them apart as qm writes it (internal/spawn).
// The long flag lists are left out, so that a word as common as "server" or
// "json" stays a pattern of the coordinator's own processes.
var ourLines = []string{
	"qm up",
	"qm up --here",
	"qm watch",
	"qm spawn worker",
	"qm spawn review --run",
	"qm questions rows",
	"qm mcp-launch",
	"qm hook",
	"claude --session-id",
	"claude --resume",
	"You are a worker started by qm. Your task is the file .local/state/quartermaster/launch/.md",
}

var (
	// psWord finds a command that lists processes: only then does a grep or
	// awk filter choose pids.
	psWord = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])ps($|[^A-Za-z0-9_.-])`)
	// ourWord is qm or claude as a word.
	ourWord = regexp.MustCompile(`(?i)(^|[^a-z0-9])(qm|claude)($|[^a-z0-9])`)
	// claudeFolder is the .claude folder on the way to something else (a
	// worktree, a project's file): it names no Claude process.
	claudeFolder = regexp.MustCompile(`(?i)\.claude/([^/*$])`)
	// expansion is a variable or substitution: a pattern with one is unread.
	expansion = regexp.MustCompile("`|\\$[A-Za-z0-9_{(@*#?!$-]")
	// signalWord is a signal's number or name. Only a real name counts, so
	// that -U501 stays an option with its value.
	signalWord = regexp.MustCompile(`(?i)^([0-9]+|(SIG)?(HUP|INT|QUIT|ILL|TRAP|ABRT|IOT|EMT|FPE|KILL|BUS|SEGV|SYS|PIPE|ALRM|TERM|URG|STOP|TSTP|CONT|CHLD|TTIN|TTOU|IO|POLL|XCPU|XFSZ|VTALRM|PROF|WINCH|INFO|USR1|USR2|PWR|STKFLT|RT(MIN|MAX)([+-][0-9]+)?))$`)
)

// killallOS is the system whose killall runs the command; tests replace it.
var killallOS = runtime.GOOS

// namesOurs tells whether a text names qm or claude.
func namesOurs(text string) bool {
	return ourWord.MatchString(claudeFolder.ReplaceAllString(text, "$1"))
}

// isOurName judges a name matched as a whole, which picks that process and no
// other: claude-helper is not claude. One with an expansion is unread, so its
// text is judged.
func isOurName(name string) bool {
	if expansion.MatchString(name) {
		return namesOurs(name)
	}
	name = filepath.Base(name)
	return slices.ContainsFunc([]string{"qm", "claude", "qm watch"}, func(n string) bool { return strings.EqualFold(name, n) })
}

// picks tells whether a pattern, a regular expression as pgrep, grep and awk
// read one, can pick one of lines: it names qm or claude, or matches a line.
func picks(pattern string, lines []string, fold, exact bool) bool {
	if namesOurs(pattern) {
		return true
	}
	if pattern == xargsInput || expansion.MatchString(pattern) {
		return false
	}
	if exact {
		pattern = "^(?:" + pattern + ")$"
	}
	if fold {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	return err == nil && slices.ContainsFunc(lines, re.MatchString)
}

// endsOurs tells whether a pkill or killall command can end qm's processes or
// Claude sessions.
func endsOurs(w []string) bool {
	switch commandName(w[0]) {
	case "pkill":
		s := readSearch(w[1:])
		return !s.zero && s.picksOurs()
	case "killall":
		return killallOurs(w[1:])
	}
	return false
}

// picksOurPids tells whether a simple command's output can be the pids of qm's
// processes or Claude sessions, chosen on purpose or with all of a user's.
// listed says the whole command runs ps.
func picksOurPids(w []string, listed bool) bool {
	args := w[1:]
	switch commandName(w[0]) {
	case "pgrep":
		return readSearch(args).picksOurs()
	case "pidof":
		return slices.ContainsFunc(args, isOurName)
	case "ps":
		return psOurs(args)
	case "grep", "egrep", "fgrep", "rg":
		return listed && grepOurs(args)
	case "awk", "gawk", "mawk", "nawk":
		return listed && awkOurs(args)
	}
	return false
}

// search is what pgrep or pkill is asked for.
type search struct {
	patterns                   []string
	full, exact, inverse, fold bool
	user                       bool // chosen by user or group
	narrow                     bool // chosen by parent, group, session, terminal or pid file
	zero                       bool // signal 0
}

// longSearchValued are pgrep's and pkill's long options that take a value.
var longSearchValued = set("--signal", "--parent", "--uid", "--euid", "--group", "--pgroup", "--session", "--terminal", "--pidfile", "--delimiter", "--ns", "--nslist", "--older", "--cgroup", "--runstates", "--env")

// readSearch reads pgrep's and pkill's arguments, macOS's and procps's.
func readSearch(args []string) (s search) {
	option := func(name, value string) {
		switch name {
		case "f", "--full":
			s.full = true
		case "x", "--exact":
			s.exact = true
		case "v", "--inverse":
			s.inverse = true
		case "i", "--ignore-case":
			s.fold = true
		case "u", "U", "G", "--uid", "--euid", "--group":
			s.user = true
		case "P", "g", "s", "t", "F", "--parent", "--pgroup", "--session", "--terminal", "--pidfile":
			s.narrow = true
		case "--signal":
			s.zero = value == "0"
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch {
		case a == "--":
			s.patterns = append(s.patterns, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "--"):
			name, value, joined := strings.Cut(a, "=")
			if !joined && longSearchValued[name] {
				value = next()
			}
			option(name, value)
		case len(a) > 1 && a[0] == '-' && signalWord.MatchString(a[1:]):
			s.zero = a == "-0"
		case len(a) > 1 && a[0] == '-':
			for k := 1; k < len(a); k++ {
				name := a[k : k+1]
				if strings.IndexByte("FGPUdgjstu", a[k]) >= 0 {
					value := a[k+1:]
					if value == "" {
						value = next()
					}
					option(name, value)
					break
				}
				option(name, "")
			}
		case a != xargsInput:
			s.patterns = append(s.patterns, a)
		}
	}
	return s
}

// picksOurs tells whether the search can pick qm's processes or Claude
// sessions. An inverted one picks all but its matches; one by user alone picks
// all of the user's.
func (s search) picksOurs() bool {
	if s.inverse {
		return len(s.patterns) > 0 || s.user
	}
	if len(s.patterns) == 0 {
		return s.user && !s.narrow
	}
	lines := ourNames
	if s.full {
		lines = ourLines
	} else if s.exact {
		// A whole name: an expression still matches as one, a literal only
		// itself.
		return slices.ContainsFunc(s.patterns, func(p string) bool {
			return isOurName(p) || regexp.QuoteMeta(p) != p && picks(p, lines, s.fold, true)
		})
	}
	return slices.ContainsFunc(s.patterns, func(p string) bool { return picks(p, lines, s.fold, s.exact) })
}

// killallOurs reads killall's arguments, macOS's and psmisc's.
func killallOurs(args []string) bool {
	var names []string
	regex, fold, user := false, false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		// signal reads the value of -s and tells whether anything is sent:
		// macOS's -s only shows what it would do.
		signal := func(value string) bool {
			if killallOS == "darwin" {
				return false
			}
			if value == "" {
				value = next()
			}
			return value != "0" && signalWord.MatchString(value)
		}
		switch {
		case a == "--":
			names = append(names, args[i+1:]...)
			i = len(args)
		case a == "-0" || a == "--signal=0" || a == "-help" || a == "--help" || a == "--list" || a == "--version":
			return false // ends nothing
		case a == "--signal":
			if !signal("") {
				return false
			}
		case a == "--regexp":
			regex = true
		case a == "--ignore-case":
			fold = true
		case a == "--user":
			user = true
			next()
		case a == "--older-than" || a == "--younger-than":
			next()
		case a == xargsInput || strings.HasPrefix(a, "--"):
		case len(a) > 1 && a[0] == '-' && signalWord.MatchString(a[1:]):
		case len(a) > 1 && a[0] == '-':
		cluster:
			for k := 1; k < len(a); k++ {
				switch c := a[k]; c {
				case 'm', 'r':
					regex = true
				case 'I':
					fold = true
				case 'd', 'l', 'V':
					return false // a dry run, or a listing
				case 's':
					if !signal(a[k+1:]) {
						return false
					}
					break cluster
				case 'u', 't', 'c', 'o', 'y', 'n', 'Z':
					value := a[k+1:]
					if value == "" {
						value = next()
					}
					user = user || c == 'u'
					if c == 'c' {
						names = append(names, value)
					}
					break cluster
				}
			}
		default:
			names = append(names, a)
		}
	}
	if len(names) == 0 {
		return user
	}
	return slices.ContainsFunc(names, func(n string) bool {
		if regex {
			return picks(n, ourNames, fold, false)
		}
		return isOurName(n)
	})
}

// psOurs tells whether ps lists only the processes of a name of ours
// (procps's -C).
func psOurs(args []string) bool {
	for i, a := range args {
		if a == "-C" && i+1 < len(args) && isOurName(args[i+1]) {
			return true
		}
	}
	return false
}

var (
	posixClass = regexp.MustCompile(`\[:[a-z]+:\]`)
	letter     = regexp.MustCompile(`[A-Za-z]`)
)

// filterOurs tells whether a filter's pattern can pick a line of ps that is
// ours. One with no letter (a blank, digits) chooses by something else.
func filterOurs(pattern string, fold bool) bool {
	return namesOurs(pattern) || letter.MatchString(posixClass.ReplaceAllString(pattern, "")) && picks(pattern, ourLines, fold, false)
}

// grepOurs reads grep's and rg's arguments. An inverted filter (-v) takes
// lines away, so it chooses none.
func grepOurs(args []string) bool {
	var patterns, operands []string
	fold, invert, given := false, false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch {
		case a == "--":
			operands = append(operands, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "--"):
			name, value, joined := strings.Cut(a, "=")
			switch name {
			case "--invert-match":
				invert = true
			case "--ignore-case":
				fold = true
			case "--regexp", "--file":
				if !joined {
					value = next()
				}
				given = true
				if name == "--regexp" {
					patterns = append(patterns, value)
				}
			}
		case len(a) > 1 && a[0] == '-':
			for k := 1; k < len(a); k++ {
				c := a[k]
				if c == 'v' {
					invert = true
				}
				if c == 'i' {
					fold = true
				}
				if strings.IndexByte("efmABCdD", c) < 0 {
					continue
				}
				value := a[k+1:]
				if value == "" {
					value = next()
				}
				if c == 'e' {
					patterns = append(patterns, value)
				}
				given = given || c == 'e' || c == 'f'
				break
			}
		default:
			operands = append(operands, a)
		}
	}
	if !given && len(operands) > 0 {
		patterns = operands[:1]
	}
	return !invert && slices.ContainsFunc(patterns, func(p string) bool { return filterOurs(p, fold) })
}

var (
	// awkNegated is a test an awk script wants to fail.
	awkNegated = regexp.MustCompile(`!~?\s*/(\\.|[^/\\\n])*/|!~\s*"[^"]*"|!=\s*"[^"]*"`)
	// awkPattern is a regular expression where awk matches lines with it, not
	// one given to a function (gsub, split).
	awkPattern = regexp.MustCompile(`(?:^|[;{}~&|\n])\s*/((?:\\.|[^/\\\n])+)/`)
)

// awkOurs reads awk's arguments: its script and the values -v sets.
func awkOurs(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-F" || a == "-f":
			i++
		case a == "-v" && i+1 < len(args):
			i++
			if _, value, _ := strings.Cut(args[i], "="); namesOurs(value) {
				return true
			}
		case len(a) > 1 && a[0] == '-':
		default:
			script := awkNegated.ReplaceAllString(a, "")
			if namesOurs(script) {
				return true
			}
			for _, m := range awkPattern.FindAllStringSubmatch(script, -1) {
				if filterOurs(m[1], false) {
					return true
				}
			}
			return false
		}
	}
	return false
}

// signalZero tells whether kill's arguments send signal 0, which only asks
// whether a process is there.
func signalZero(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "-0", "-s0", "-n0", "--signal=0":
		return true
	case "-s", "-n", "--signal":
		return len(args) > 1 && args[1] == "0"
	}
	return false
}
