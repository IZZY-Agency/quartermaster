package hooks

import (
	"slices"
	"strings"
)

// forcePushReason is what a refused worker reads.
const forcePushReason = "Do not force push (git push -f, --force, --force-with-lease, --force-if-includes, --mirror or a +refspec), which can overwrite remote history: merge the base branch into your branch and push normally, and if history truly must be rewritten, stop and report to the coordinator."

// forcePushGate refuses a git push that can overwrite remote history. It is
// never softened to a note: the harm is to work already pushed.
func forcePushGate(c *call) (result, error) {
	cmd, _ := c.in.ToolInput["command"].(string)
	if c.in.ToolName != "Bash" || !forcePush(cmd) {
		return result{}, nil
	}
	return result{deny: forcePushReason}, nil
}

// forcePush tells whether a Bash command forces a push: git push with -f
// (alone or among other short flags), --force, --force-with-lease,
// --force-if-includes, --mirror or a refspec that starts with "+". git may be
// a path, stand behind rtk, and take its own options before push. A deletion
// is no force. It looks into what the launch gate looks into (wrappers, sh -c,
// eval, find -exec, tmux and agterm commands, substitutions).
//
// It is a guard against accidents, not a sandbox. Out of its reach: a git
// alias, from -c alias.x=... or a config file, and a shell alias or function
// with another name; a force set by git's config (remote.<name>.mirror or a
// "+" in remote.<name>.push); a script file, a command another program builds
// or runs (python -c, git submodule foreach, git rebase -x) and one piped or
// fed by a here-document into a shell; a flag, a refspec or the word push that
// comes from a variable, a substitution, a shell's operands or xargs' input;
// and plumbing such as git send-pack. Where the reader it shares with the
// other guards stops short, so does this one: a case pattern's ")" ends a
// quoted $(...) early.
//
// As in patternKill, what either reading of a here-document finds counts, and
// readParens is none of them: an apostrophe in a commit message would end the
// substitution.
func forcePush(cmd string) bool {
	return slices.ContainsFunc([]reading{readDocs, readDocsInParens}, func(r reading) bool {
		// The command as written, which has what a process substitution
		// runs, and with the redirections the reader splits at taken out.
		aside := r.redirectsAside(cmd)
		return r.forcePush(cmd) || aside != cmd && r.forcePush(aside)
	})
}

// redirectsAside takes out of cmd the redirections the reader splits a
// command at, &> and a process substitution, so that a flag after one (git
// push &>log -f) stays with its command.
func (r reading) redirectsAside(cmd string) string {
	cmd = strings.ReplaceAll(cmd, "&>", ">")
	var b strings.Builder
	kept := 0 // the start of what is not written yet
	for i := 0; i+1 < len(cmd); i++ {
		if (cmd[i] != '<' && cmd[i] != '>') || cmd[i+1] != '(' {
			continue
		}
		if end := r.closingParen(cmd, i+2); end > 0 {
			b.WriteString(cmd[kept:i])
			b.WriteString(" _ ") // a word in its place: a redirection's file
			i, kept = end, end+1
		}
	}
	b.WriteString(cmd[kept:])
	return b.String()
}

// forcePush is forcePush as one reading finds it.
func (r reading) forcePush(cmd string) bool {
	segs, subs, joins := r.parseJoined(cmd)
	for i, seg := range segs {
		// An array's values (args=(git push -f)) are no command.
		if !joins[i].array && r.forcesPush(seg) {
			return true
		}
	}
	return slices.ContainsFunc(subs, r.forcePush)
}

// forcesPush tells whether one simple command forces a push.
func (r reading) forcesPush(seg []string) bool {
	return r.runForcesPush(launchWords(seg))
}

// runForcesPush is forcesPush for a command's words, wrappers and
// redirections dropped.
func (r reading) runForcesPush(w []string) bool {
	if len(w) == 0 {
		return false
	}
	switch commandName(w[0]) {
	case "git":
		return gitForces(w[1:])
	case "git-push":
		return pushForces(w[1:])
	case "rtk":
		return r.rtkForces(w[1:])
	}
	cmds, actions, _ := nested(w)
	return slices.ContainsFunc(cmds, r.forcePush) || slices.ContainsFunc(actions, r.forcesPush)
}

// rtkRunners are rtk's subcommands that run the command they are given
// (proxy is the old name of bypass).
var rtkRunners = map[string]bool{"proxy": true, "bypass": true, "run": true, "err": true, "test": true, "summary": true}

// rtkForces tells whether rtk's arguments force a push: rtk git, or a runner
// of such a command. A runner takes the command as words, or as one string,
// which it splits into words or hands to a shell; run also takes one after -c.
func (r reading) rtkForces(args []string) bool {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		args = args[1:]
	}
	if len(args) == 0 {
		return false
	}
	if args[0] == "git" {
		return gitForces(args[1:])
	}
	if !rtkRunners[args[0]] {
		return false
	}
	args = args[1:]
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		flag, value, valued := strings.Cut(args[0], "=")
		args = args[1:]
		if flag == "--" {
			break
		}
		command := flag == "-c" || flag == "--command"
		if !command && flag != "--shell" {
			continue
		}
		if !valued && len(args) > 0 {
			value, args = args[0], args[1:]
		}
		if command {
			return r.forcePush(value)
		}
	}
	if len(args) == 1 {
		return r.forcePush(args[0])
	}
	// Not through forcesPush: the redirections are gone, and dropping them
	// again at each of a chain's runners would copy the rest every time.
	w, _ := unwrapAll(args)
	return r.runForcesPush(w)
}

// gitValueFlags are git's own options that take the next word as their value;
// none can be shortened or merged with it.
var gitValueFlags = map[string]bool{
	"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true,
	"--config-env": true, "--attr-source": true, "--shallow-file": true, "--super-prefix": true,
}

// gitEndFlags are git's own options with which it prints something and runs
// no command.
var gitEndFlags = map[string]bool{
	"-v": true, "--version": true, "-h": true, "--help": true,
	"--exec-path": true, "--html-path": true, "--man-path": true, "--info-path": true,
}

// gitForces tells whether git's arguments force a push: its first word that is
// no option of git's own is push.
func gitForces(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case gitEndFlags[a]:
			return false
		case gitValueFlags[a]:
			i++
		case !strings.HasPrefix(a, "-"):
			return a == "push" && pushForces(args[i+1:])
		}
	}
	return false
}

// pushValueOptions are push's long options that take the next word as their
// value when none is attached with "=".
var pushValueOptions = []string{"push-option", "receive-pack", "exec", "repo", "recurse-submodules"}

// pushForces tells whether git push's arguments force it. Of its short options
// only -o takes a value: the rest of its word, or the next word.
func pushForces(args []string) bool {
	options := true
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "+"):
			return true // a refspec, wherever it stands
		case !options || len(a) < 2 || a[0] != '-':
		case a == "--" || a == "--end-of-options":
			options = false
		case a[1] == '-':
			name, _, valued := strings.Cut(a[2:], "=")
			if forcingOption(name) {
				return true
			}
			// git takes a prefix for the whole name.
			if !valued && slices.ContainsFunc(pushValueOptions, func(o string) bool { return strings.HasPrefix(o, name) }) {
				i++
			}
		default:
			for k := 1; k < len(a); k++ {
				if a[k] == 'f' {
					return true
				}
				if a[k] == 'o' {
					if k == len(a)-1 {
						i++
					}
					break
				}
			}
		}
	}
	return false
}

// forcingOption tells whether a long option of git push, given without its
// dashes and value, overwrites remote history. git takes any prefix that only
// one option has; those of the force options from "for" on count, even the
// ones git refuses as ambiguous (--forc), and so does any prefix of mirror,
// the one option that starts with m.
func forcingOption(name string) bool {
	shortens := func(long string) bool { return strings.HasPrefix(long, name) }
	return name != "" && shortens("mirror") ||
		strings.HasPrefix(name, "for") && (shortens("force-with-lease") || shortens("force-if-includes"))
}
