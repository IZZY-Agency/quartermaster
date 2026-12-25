package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/problem"
	"github.com/IZZY-Agency/quartermaster/internal/reviewin"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

var problemUsage = fmt.Sprintf(`usage:
  qm problem TEXT

Records a problem with your task or its environment where the owner reads
it: a file the brief names that is missing, a tool that fails without an
error, a credential that does not work, a brief that contradicts the code.
Report each problem once, when it stops or bends the work; a finding about
the code is no problem.

TEXT names what is broken, on one line of at most %d characters (every word
after problem is the text). It holds no secret value and no file contents:
the decision log keeps it, and qm report shows it.

The record holds the time, the repository and branch, the qm up project and
the session's name. qm watch tells the coordinator once, and qm report groups
the same problem reported again. It is always a task problem, one somebody
has to act on. A reviewer reports its problems in the problems field of its
findings instead, each a task or an environment problem.

qm problem always answers with the same line: go on with the work that does
not need what is broken, and message the coordinator only when you are
blocked.
`, problem.MaxLen)

// problemReply is what qm problem always answers once the problem is kept.
const problemReply = "problem recorded: go on with the work that does not need what is broken, and message the coordinator only when you are blocked"

func init() {
	commands["problem"] = command{"record a problem with the task or its environment: qm problem TEXT", runProblem}
}

func runProblem(args []string, stdout, stderr io.Writer) int {
	if isHelp(args) {
		_, _ = fmt.Fprint(stdout, problemUsage)
		return 0
	}
	text, err := problemText(args)
	if err != nil {
		printErr(stderr, "qm problem", err)
		_, _ = fmt.Fprint(stderr, problemUsage)
		return 2
	}
	if err := recordProblem(text, stderr); err != nil {
		printErr(stderr, "qm problem", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, problemReply)
	return 0
}

// problemText is the problem's text: the words after problem (after --, when
// it comes first), on one line. None, a flag, or a text over problem.MaxLen
// characters is a usage error.
func problemText(args []string) (string, error) {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	} else if len(args) > 0 && strings.HasPrefix(args[0], "-") {
		return "", fmt.Errorf("%w: unknown flag %s (put -- before a text that starts with -)", errUsage, args[0])
	}
	text := problem.Clean(strings.Join(args, " "))
	if text == "" {
		return "", fmt.Errorf("%w: say what is broken", errUsage)
	}
	if n := utf8.RuneCountInString(text); n > problem.MaxLen {
		return "", fmt.Errorf("%w: the text has %d characters, over the %d a problem keeps: name what is broken, without file contents", errUsage, n, problem.MaxLen)
	}
	return text, nil
}

// recordProblem appends text as a task problem record of this session: its
// repository and branch (the working folder's), its qm up project and its
// name (QM_SESSION_NAME). It holds no session id: qm report takes a record's
// Session for a coordinator's.
//
// A folder that cannot be read (a worktree removed under the worker) leaves
// the repository and branch out, never the problem; a project that cannot be
// read is said on stderr, and the problem is kept without it.
func recordProblem(text string, stderr io.Writer) error {
	rec := route.Record{Time: time.Now().UTC(), Kind: problem.Kind, ProblemKind: problem.Task, Detail: text, Name: os.Getenv("QM_SESSION_NAME")}
	wd, err := upWorkDir()
	if err == nil {
		rec.Project = wd
		if top, branch, err := reviewin.Repo(wd); err == nil {
			rec.Project, rec.Branch = top, branch
		}
	}
	if rec.UpProject, err = upProjectID(wd); err != nil {
		printErr(stderr, "qm problem: note: project not read, the problem is kept without it", err)
	}
	return declog.Append(rec)
}

// upProjectID is the id of the qm up project a session in folder wd belongs
// to: QM_PROJECT_ID, else the folder's project, as qm up done finds it; ""
// for none, and for a folder "" (unknown). An error when the folder's project
// cannot be read.
func upProjectID(wd string) (string, error) {
	if id := os.Getenv("QM_PROJECT_ID"); id != "" {
		return id, nil
	}
	if wd == "" {
		return "", nil
	}
	p, ok, err := up.ProjectFor(wd)
	if err != nil || !ok {
		return "", err
	}
	return p.ID, nil
}
