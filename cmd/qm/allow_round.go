package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/reviewin"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

func init() {
	commands["allow-round"] = command{"give the go for one more review round past the round limit: qm allow-round [--repo DIR]", runAllowRound}
}

const allowRoundUsage = `usage:
  qm allow-round [--repo DIR]

Gives the go for one more review round of the branch checked out in DIR (the
current folder by default) past review.round_limit (3 rounds by default): the
next qm spawn review, or qm spawn worker --type review, of that branch runs,
and the one after it needs a new go. The go is recorded in the decision log.
When the next round is not refused (it is within the limit, there is no limit,
or it has its go already), it says that no go is needed and records nothing.

It is the coordinator's command: it refuses in a session qm started (QM_ROLE
set). A session no coordinator started is its own coordinator and gives the
go itself. First rule on each open finding: fix it, or decline it with the
reason written on the pull request; give the go only when the fixes need a
check.
`

// runAllowRound runs qm allow-round. Exit 2 on bad input, 1 when it is
// refused or fails.
func runAllowRound(args []string, stdout, stderr io.Writer) int {
	if isHelp(args) {
		_, _ = fmt.Fprint(stdout, allowRoundUsage)
		return 0
	}
	err := allowRound(args, stdout, stderr)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		printErr(stderr, "qm allow-round", err)
		_, _ = fmt.Fprint(stderr, allowRoundUsage)
		return 2
	default:
		printErr(stderr, "qm allow-round", err)
		return 1
	}
}

// allowRound records a go for the next review round of the branch at --repo
// when the round limit would refuse that round; otherwise it says that no go
// is needed and records nothing, so a go is never stored up for later.
func allowRound(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("qm allow-round", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "the folder of the branch under review (its worktree)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if role := os.Getenv("QM_ROLE"); role != "" {
		return fmt.Errorf("refused in a session qm started (QM_ROLE=%s): the go is the coordinator's. Send it the open findings, each with what you would do about it, and wait for its go", role)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	limit := roundLimit(cfg, stderr, "qm allow-round")
	if limit == 0 {
		return sayLine(stdout, "no go is needed: review rounds have no limit (review.round_limit is 0)")
	}
	r, err := reviewin.RoundsAt(*repo)
	if err != nil {
		return err
	}
	switch {
	case r.Branch == "":
		return sayLine(stdout, "no go is needed: the reviews of %s are not counted, so no round limit holds them", branchLabel(""))
	case r.HasGo():
		return sayLine(stdout, "no go is needed: %s already has its go", r.RoundName())
	case !r.Refused(limit):
		return sayLine(stdout, "no go is needed: %s is within the limit of %d", r.RoundName(), limit)
	}
	rec := route.Record{Time: time.Now().UTC(), Kind: reviewin.GoKind, Project: r.Project, Branch: r.Branch, Round: r.Limited}
	if err := declog.Append(rec); err != nil {
		return err
	}
	return sayLine(stdout, "go given: %s may run, once", r.RoundName())
}

// coordinated reports whether this is a session qm started (QM_ROLE set: a
// worker or a reviewer), whose coordinator gives the go past the round limit.
func coordinated() bool { return os.Getenv("QM_ROLE") != "" }

// roundLimit is review.round_limit; a bad value is said on stderr, and the
// default holds.
func roundLimit(cfg config.Config, stderr io.Writer, prefix string) int {
	n, err := cfg.RoundLimit()
	if err != nil {
		printLine(stderr, "%s: warning: %v; the default, %d, holds", prefix, err, n)
	}
	return n
}

// enforceRoundLimit refuses the next review round of a repository's branch
// past the round limit with no go: a *reviewin.LimitError. With no limit it
// counts nothing; a log it cannot read is an error, so the limit holds.
func enforceRoundLimit(top, branch string, stderr io.Writer, prefix string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	limit := roundLimit(cfg, stderr, prefix)
	if limit == 0 {
		return nil
	}
	r, err := reviewin.LimitRounds(top, branch)
	if err != nil {
		return fmt.Errorf("counting the review rounds for the round limit: %w", err)
	}
	return reviewin.CheckLimit(r, limit, coordinated())
}

// previewRoundLimit says on stderr, for a preview, that command would refuse
// the next review round count gives; it refuses nothing, and a limit it
// cannot check is a warning.
func previewRoundLimit(count func() (reviewin.Rounds, error), stderr io.Writer, prefix, command string) {
	cfg, err := config.Load()
	if err != nil {
		printLine(stderr, "%s: warning: round limit not checked: %v", prefix, err)
		return
	}
	limit := roundLimit(cfg, stderr, prefix)
	if limit == 0 {
		return
	}
	r, err := count()
	if err != nil {
		printLine(stderr, "%s: warning: round limit not checked: %v", prefix, err)
		return
	}
	var refused *reviewin.LimitError
	if errors.As(reviewin.CheckLimit(r, limit, coordinated()), &refused) {
		printLine(stderr, "%s: warning: %s", prefix, refused.Preview(command))
	}
}

// sayLine writes one line to w.
func sayLine(w io.Writer, format string, args ...any) error {
	_, err := fmt.Fprintf(w, format+"\n", args...)
	return err
}
