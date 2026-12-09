// Package reviewin builds the input for routing one review: the prompt, the
// size and paths of the diff under review, and the round, counted from the
// decision log so that the reviewer's caller need not supply it.
package reviewin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/gitcmd"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// DefaultBase is the ref the diff under review is taken against when the
// repository does not name its remote's default branch (origin/HEAD).
const DefaultBase = "origin/main"

// Base is the ref a review of the repository at dir is taken against:
// origin/HEAD's target (origin/master, origin/develop...) when the remote
// names one, else DefaultBase.
func Base(dir string) string {
	out, err := git(dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	if b := strings.TrimSpace(out); err == nil && b != "" && !strings.HasPrefix(b, "-") {
		return b
	}
	return DefaultBase
}

// DefaultBranch is the local name of the branch Base points at
// ("origin/main" gives "main").
func DefaultBranch(dir string) string {
	b := Base(dir)
	if _, name, ok := strings.Cut(b, "/"); ok {
		return name
	}
	return b
}

// For builds the review input for the repository at repo: the prompt read
// from promptFile, and the diff from `git diff BASE...HEAD` (base "" is
// Base(repo)). Round 0 means "count it": 1 plus the review records logged
// for this repository and branch since the branch forked from base.
// Input.Repo is the top-level path.
func For(repo, base, promptFile string, round int) (route.ReviewInput, error) {
	in, _, err := ForRange(repo, base, "", promptFile, round)
	return in, err
}

// ForRange is For with the diff taken from spec (see ParseRange; "" is
// BASE...HEAD): the size and paths in the input are those of that range. The
// round is still counted from base. It also returns the range, resolved.
func ForRange(repo, base, spec, promptFile string, round int) (route.ReviewInput, Range, error) {
	if round < 0 {
		return route.ReviewInput{}, Range{}, fmt.Errorf("review input: round %d is negative", round)
	}
	prompt, err := os.ReadFile(promptFile)
	if err != nil {
		return route.ReviewInput{}, Range{}, fmt.Errorf("review input: %w", err)
	}
	top, branch, err := Repo(repo)
	if err != nil {
		return route.ReviewInput{}, Range{}, err
	}
	rng, err := ParseRange(top, base, spec)
	if err != nil {
		return route.ReviewInput{}, Range{}, err
	}
	rng.Branch = branch
	// The branch and the head are read twice, once each way round; a checkout
	// that switched in between has no one branch to count the review for.
	if _, again, err := Repo(top); err != nil || again != branch {
		return route.ReviewInput{}, Range{}, fmt.Errorf("review input: the checkout changed branch while qm read it (%q, then %q); run the review again", branch, again)
	}
	stats, err := numstat(top, rng.Diff)
	if err != nil {
		return route.ReviewInput{}, Range{}, err
	}
	lines, paths := sumStats(stats)
	if round == 0 {
		if rng.Base == "" && branch != "" {
			return route.ReviewInput{}, Range{}, fmt.Errorf("review input: %s is not a commit in this repository, so there is nothing to count the review rounds against; pass --base or --round", Base(top))
		}
		if round, err = Round(top, branch, rng.Base); err != nil {
			return route.ReviewInput{}, Range{}, err
		}
	}
	return route.ReviewInput{
		Prompt:    string(prompt),
		Round:     round,
		DiffLines: lines,
		DiffFiles: len(paths),
		Paths:     paths,
		Repo:      top,
	}, rng, nil
}

// Repo returns the top-level path of the repository that holds dir ("" is
// the working directory) and its current branch; branch is "" on a detached
// HEAD.
func Repo(dir string) (top, branch string, err error) {
	if dir == "" {
		dir = "."
	}
	out, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", err
	}
	top = strings.TrimSpace(out)
	// With --quiet, symbolic-ref exits 1 without a message only when HEAD is
	// not a symbolic ref (detached); any other failure is an error.
	out, err = git(dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	var exit *exec.ExitError
	switch {
	case err == nil:
		branch = strings.TrimSpace(out)
	case errors.As(err, &exit) && exit.ExitCode() == 1:
	default:
		return "", "", err
	}
	return top, branch, nil
}

// workerLead is how long before the branch's oldest commit its worker may
// have been spawned; worker records older than that belong to an earlier
// branch of the same name.
const workerLead = 24 * time.Hour

// workerSlack is how far before a worker record a review record still
// belongs to it: a reviewer session's own review record is written 1 µs
// before its worker record.
const workerSlack = time.Millisecond

// Round is the next review round for a repository's branch: 1 plus the
// review records logged for that project and branch since the branch began.
// It began at the earlier of the fork time (the commit time of git
// merge-base base HEAD) and the branch's first worker record, so a rebase or
// a merge of main, which moves the merge base forward, does not reset the
// count. Worker records from before the branch's oldest own commit (author
// time, which a rebase keeps) less workerLead are an earlier branch of the
// same name and are ignored, so a reused name still starts at round 1. When
// there is no merge base, every record of the branch counts. A detached HEAD
// (branch "") has no history to count, so its round is 1.
func Round(project, branch, base string) (int, error) {
	r, err := CountRounds(project, branch, base)
	return r.Next, err
}

// GoKind is the Kind of the decision-log record of a go: the coordinator's
// leave for one more review round of a branch past the round limit (qm
// allow-round). Its Round is the round it was given for, as Rounds.Limited
// counts them.
const GoKind = "go"

// AgentVerdict is the verdict in the Detail of the review record the
// reviewer-model rule logs for a review run as a Claude Agent call. Routing
// counts such a review as a round; the round limit does not.
const AgentVerdict = "agent"

// Rounds is a branch's review rounds, as qm counts them.
type Rounds struct {
	Project, Branch string
	// Next is the round the branch's next review is routed as: 1 plus every
	// review logged since the branch began (see Round), Agent-tool reviews
	// included.
	Next int
	// Limited is the round the next review is for the round limit: 1 plus the
	// reviews qm started in the same span (qm spawn review, qm spawn worker
	// --type review). Agent-tool reviews are not counted: the reviewer-model
	// rule matches an Agent call on a word of its description, so a multi-agent
	// review in the owner's own session would use the limit up.
	Limited int
	// goes holds the rounds, as Limited counts them, a go was given for.
	goes map[int]bool
}

// CountRounds counts a branch's review rounds and goes in the span Round
// counts the rounds in. A detached HEAD (branch "") has none: its next round
// is 1.
func CountRounds(project, branch, base string) (Rounds, error) {
	rounds := Rounds{Project: project, Branch: branch, Next: 1, Limited: 1}
	if branch == "" {
		return rounds, nil
	}
	all, err := declog.Read(time.Time{})
	if err != nil {
		return Rounds{}, err
	}
	since := ForkTime(project, base)
	if !since.IsZero() {
		oldest := oldestCommitTime(project, base)
		fromWorker := false
		for _, r := range all {
			if r.Kind == "worker" && r.Project == project && r.Branch == branch && r.Time.Before(since) &&
				(oldest.IsZero() || !r.Time.Before(oldest.Add(-workerLead))) {
				since, fromWorker = r.Time, true
			}
		}
		if fromWorker {
			// A --type review session writes its review record just before
			// its worker record (spawn.workerRecords); that round counts.
			since = since.Add(-workerSlack)
		}
	}
	for _, r := range all {
		if r.Time.Before(since) || r.Project != project || r.Branch != branch {
			continue
		}
		switch r.Kind {
		case "review":
			rounds.Next++
			if !agentReview(r) {
				rounds.Limited++
			}
		case GoKind:
			if rounds.goes == nil {
				rounds.goes = map[int]bool{}
			}
			rounds.goes[r.Round] = true
		}
	}
	return rounds, nil
}

// agentReview reports whether r is the review record of a Claude Agent-tool
// review (AgentVerdict).
func agentReview(r route.Record) bool {
	var d struct {
		Verdict string `json:"verdict"`
	}
	return json.Unmarshal([]byte(r.Detail), &d) == nil && d.Verdict == AgentVerdict
}

// LimitRounds counts the review rounds of a repository's branch for the round
// limit: against the default base (Base, or its local branch), whatever base
// a review names, so that every review of the branch and every go for it
// counts in one span, which no --base moves. With no default base to resolve,
// every record of the branch counts.
func LimitRounds(top, branch string) (Rounds, error) {
	base := ""
	if rng, err := ParseRange(top, "", ""); err == nil {
		base = rng.Base
	}
	return CountRounds(top, branch, base)
}

// RoundsAt is LimitRounds for the branch checked out at dir.
func RoundsAt(dir string) (Rounds, error) {
	top, branch, err := Repo(dir)
	if err != nil {
		return Rounds{}, err
	}
	return LimitRounds(top, branch)
}

// HasGo reports whether a go was given for the next round (Limited).
func (r Rounds) HasGo() bool { return r.goes[r.Limited] }

// Refused reports whether the round limit refuses the branch's next round:
// it is past the limit and has no go (limit 0 is no limit).
func (r Rounds) Refused(limit int) bool {
	return limit > 0 && r.Branch != "" && r.Limited > limit && !r.HasGo()
}

// LimitError is the refusal of a review round past the round limit.
type LimitError struct {
	Rounds
	Limit int
	// Coordinated is a session qm started (QM_ROLE set): its coordinator
	// gives the go. Otherwise the session is its own coordinator.
	Coordinated bool
}

// CheckLimit is the round limit's verdict on the next round of r: a
// *LimitError when it is refused, else nil. coordinated is a session qm
// started (QM_ROLE set).
func CheckLimit(r Rounds, limit int, coordinated bool) error {
	if !r.Refused(limit) {
		return nil
	}
	return &LimitError{Rounds: r, Limit: limit, Coordinated: coordinated}
}

// GoCommand is the command that gives the go for one more review round of
// the branch checked out at top.
func GoCommand(top string) string {
	return "qm allow-round --repo " + launch.Quote(top)
}

// RoundName names the next round of r as the round limit counts it.
func (r Rounds) RoundName() string {
	return fmt.Sprintf("round %d of the reviews of branch %s", r.Limited, r.Branch)
}

// past says which round is past which limit, and what was counted.
func (e *LimitError) past() string {
	unit := "rounds"
	if e.Limit == 1 {
		unit = "round"
	}
	return fmt.Sprintf("%s (counting qm spawn review and qm spawn worker --type review; Agent-tool reviews are not counted) is past the limit of %d %s", e.RoundName(), e.Limit, unit)
}

func (e *LimitError) Error() string {
	if e.Coordinated {
		return e.past() + ", and the coordinator has given no go for it, so it is refused before any reviewer starts. " +
			"Send the coordinator the open findings, each with what you would do about it, and wait for its go (" + GoCommand(e.Project) + ") before you run the review again."
	}
	return e.past() + ", and no go was given for it, so it is refused before any reviewer starts. " +
		"No coordinator started this session (QM_ROLE is not set), so it is its own coordinator: rule on each open finding " +
		"(fix it, or decline it with the reason written on the pull request), and only when the fixes need a check, " +
		"give the go for one more round with " + GoCommand(e.Project) + "."
}

// Preview is the refusal as a preview says it, after the name of the
// command that would refuse: "qm spawn review would refuse it: ...".
func (e *LimitError) Preview(command string) string {
	return command + " would refuse it: " + e.past() + ", and no go was given for it"
}

// ForkTime is the commit time of the merge base of base and HEAD in the
// repository at dir: when the branch forked. Zero when git cannot tell.
func ForkTime(dir, base string) time.Time {
	if base == "" || strings.HasPrefix(base, "-") {
		return time.Time{}
	}
	mb, err := git(dir, "merge-base", "--end-of-options", base, "HEAD")
	if err != nil {
		return time.Time{}
	}
	out, err := git(dir, "show", "-s", "--format=%ct", strings.TrimSpace(mb))
	if err != nil {
		return time.Time{}
	}
	secs, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(secs, 0).UTC()
}

// oldestCommitTime is the author time of the oldest commit on HEAD that is
// not on base (author times survive a rebase). Zero when there is none.
func oldestCommitTime(dir, base string) time.Time {
	if base == "" || strings.HasPrefix(base, "-") {
		return time.Time{}
	}
	out, err := git(dir, "log", "--no-merges", "--format=%at", "--end-of-options", base+"..HEAD")
	if err != nil {
		return time.Time{}
	}
	var oldest time.Time
	for _, f := range strings.Fields(out) {
		secs, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			continue
		}
		if t := time.Unix(secs, 0).UTC(); oldest.IsZero() || t.Before(oldest) {
			oldest = t
		}
	}
	return oldest
}

// git runs git in dir and returns its stdout. A failure carries git's stderr
// and wraps the *exec.ExitError, so callers can read the exit code.
func git(dir string, args ...string) (string, error) {
	cmd := gitcmd.Command(context.Background(), dir, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), msg, err)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return stdout.String(), nil
}
