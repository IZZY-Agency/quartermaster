package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/outcomes"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

const dateLayout = "2006-01-02"

const reportUsage = `usage:
  qm report [--since DAY] [--baseline [--before DAY] [--project TEXT]]

What workers cost and how their reviews went, by tier and by worker, from the
decision log and Claude Code's transcripts; gh describes each pull request.
DAY is YYYY-MM-DD.

  --since DAY     the period's tables take only the decisions on or after this
                  day; --baseline can use older decision records and transcripts
  --baseline      also take medians per type from worker transcripts before
                  --before, and flag workers below opus/high that did worse
                  (P1+P2 medians need decision records from before --before)
  --before DAY    with --baseline: transcripts before this day (default: the
                  day of the first decision record)
  --project TEXT  with --baseline: only transcripts whose project folder name
                  contains TEXT (repeatable); the P1+P2 medians then take only
                  the workers whose transcript is one of them

ROUNDS is the highest round number among a worker's reviews, not their count.
A review counts for one worker: the worker whose session ran it, else the
latest worker on its branch when it began. A review with no recorded branch, or
of a range that ends off it, is placed by its session only. The pull request
under review is recorded and places no review yet. A record of an older
version names no session. P1+P2 adds the findings up. It is n/a when none of a
worker's reviews has findings qm reads: there is none, or only Agent reviews
and reviewer sessions, which add a round only.

COORDINATOR SESSIONS are the sessions qm up logged as a project's coordinator
and those that ran qm spawn worker, when they replied in those days and are no
worker. A session with a worker record is never listed, also when it was a
worker before --since and adopted as a coordinator later: its cost in those
days is then in neither table. An older version's worker record does not name
the session that spawned it, and neither does one whose session could not be
told. The cost is that of the whole session, other days included.

OVERRIDES: per table row, the picks that --force or the coordinator's hint
moved off the table's pick, to a stronger or a weaker tier, and the tier they
went to most often. A pick logged without the table's pick is not guessed:
it is counted as not recorded.

GUARD COUNTS: for read-budget and raw-launch-gate, the calls each denied, the
calls it only noted (note mode, or once softened), its softenings, and the
sessions they came from. Records from before every denial and note was logged
hold only the softenings: their denials and notes show "no data". When the
days mix both, a line under the table counts the softenings with no denials
logged behind them, and says the denials and notes are a lower bound.

PROBLEMS: what sessions (qm problem) and reviewers (a review's problems)
found broken in their task or environment. Task problems are listed: the same
problem reported again, in any case or spacing, is one row: how many times,
from how many sessions (a review counts as one), and from whom (session,
review or both), most reported first, in its latest wording. Environment
problems are one row per cause, with how many and from how many reviews.
Those logged before qm kept the kind are counted as "kind not recorded".

n/a or "no data" marks a figure with nothing recorded behind it; it is not 0.
`

func init() {
	commands["report"] = command{"print what workers cost and how their reviews went", runReport}
}

func runReport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {} // printed below, on stdout for -h
	since := fs.String("since", "", "only decisions on or after this day (YYYY-MM-DD)")
	baseline := fs.Bool("baseline", false, "compute medians per Type from worker transcripts before --before and flag against them (P1+P2 medians need decision records from before --before)")
	var projects stringList
	fs.Var(&projects, "project", "with --baseline: only transcripts whose project folder name contains this text (repeatable)")
	before := fs.String("before", "", "with --baseline: transcripts before this day (default: the day of the first decision record)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprint(stdout, reportUsage)
			return 0
		}
		_, _ = fmt.Fprint(stderr, reportUsage)
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "qm report: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if (*before != "" || len(projects) > 0) && !*baseline {
		_, _ = fmt.Fprintln(stderr, "qm report: --before and --project need --baseline")
		return 2
	}
	var sinceT time.Time
	if *since != "" {
		t, err := time.ParseInLocation(dateLayout, *since, time.Local)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "qm report: --since: %v\n", err)
			return 2
		}
		sinceT = t
	}
	all, err := declog.Read(time.Time{})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "qm report: %v\n", err)
		return 1
	}
	var recs, earlier []route.Record
	for _, r := range all {
		if r.Time.Before(sinceT) {
			earlier = append(earlier, r)
		} else {
			recs = append(recs, r)
		}
	}
	cl, err := outcomes.DefaultClaude()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "qm report: %v\n", err)
		return 1
	}
	finder := &outcomes.WorkerFinder{Claude: cl, Owned: map[string]bool{}}
	for _, r := range all {
		if r.Kind == "worker" && r.ClaudeSession != "" {
			finder.Owned[r.ClaudeSession] = true
		}
	}
	in := outcomes.Input{
		Records: recs,
		Earlier: earlier,
		Since:   sinceT,
		Worker: func(r route.Record) (outcomes.Transcript, bool) {
			return finder.Find(r.ClaudeSession, r.Name)
		},
		Session: func(id string) (outcomes.Transcript, bool) {
			t, ok, err := cl.IDTranscript(id)
			return t, ok && err == nil
		},
		PR: ghPR,
	}
	if *baseline {
		beforeT, err := baselineBefore(*before, all)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "qm report: %v\n", err)
			return 2
		}
		cfg, err := config.Load()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "qm report: %v\n", err)
			return 1
		}
		m, err := outcomes.NewMatcher(cfg.Report.WorkerMarkers)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "qm report: %v\n", err)
			return 2
		}
		in.Baseline = buildBaseline(cl, m, all, beforeT, projects)
		in.Baseline.Write(stdout)
		_, _ = fmt.Fprintln(stdout)
	}
	outcomes.Build(in).Write(stdout)
	return 0
}

// baselineBefore is the --before day, else the day of the first decision record.
func baselineBefore(flagVal string, all []route.Record) (time.Time, error) {
	if flagVal != "" {
		t, err := time.ParseInLocation(dateLayout, flagVal, time.Local)
		if err != nil {
			return t, fmt.Errorf("--before: %w", err)
		}
		return t, nil
	}
	if len(all) == 0 {
		return time.Time{}, fmt.Errorf("--baseline needs --before: the decision log is empty")
	}
	first := all[0].Time.Local()
	for _, r := range all {
		if r.Time.Before(all[0].Time) {
			first = r.Time.Local()
		}
	}
	return time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, time.Local), nil
}

// worktreeSuffix cuts a worktree path back to its repository folder.
var worktreeSuffix = regexp.MustCompile(`/\.claude/worktrees/.*$`)

// branchKey identifies a branch across a repository and its worktrees; "" for
// a transcript with no feature branch.
func branchKey(t outcomes.Transcript) string {
	switch t.Branch {
	case "", "main", "master", "HEAD":
		return ""
	}
	return worktreeSuffix.ReplaceAllString(t.Cwd, "") + "\x00" + t.Branch
}

// buildBaseline reads the worker transcripts that started before the cutoff,
// by the first-prompt markers of the 2026-11-19 analysis, from the projects
// whose folder name contains one of projects (all when empty). Coordinators
// (outcomes.Coordinators) never count.
func buildBaseline(cl outcomes.Claude, m outcomes.Matcher, all []route.Record, before time.Time, projects []string) *outcomes.Baseline {
	names := cl.NamesByID()
	typeByName, typeByID := map[string]string{}, map[string]string{}
	coordinators := map[string]bool{}
	for _, id := range outcomes.Coordinators(all) {
		coordinators[id] = true
	}
	for _, r := range all {
		if r.Kind == "worker" && r.Name != "" {
			typeByName[r.Name] = r.Type
		}
		if r.Kind == "worker" && r.ClaudeSession != "" {
			typeByID[r.ClaudeSession] = r.Type
		}
	}
	type entry struct {
		t        outcomes.Transcript
		typ      string
		reviewer bool
	}
	var entries []entry
	read := map[string]bool{} // the sessions read in the projects asked for
	reviewers := map[string]int{}
	paths, _ := cl.AllTranscripts()
	// The sessions that ran: a start qm up logged without one takes no reviews.
	ran := map[string]bool{}
	for _, p := range paths {
		ran[strings.TrimSuffix(filepath.Base(p), ".jsonl")] = true
	}
	for _, p := range paths {
		folder := filepath.Base(filepath.Dir(p))
		if !matchesProject(folder, projects) {
			continue
		}
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		if coordinators[id] {
			continue
		}
		t, err := outcomes.ReadTranscript(p)
		if err != nil {
			continue
		}
		read[id] = true
		start, err := time.Parse(time.RFC3339, t.Start)
		if err != nil || !start.Before(before) || !m.IsWorker(t) {
			continue
		}
		typ, ok := typeByID[id]
		if !ok {
			typ = typeByName[names[id]]
		}
		e := entry{t: t, typ: typ, reviewer: m.IsReviewer(t) || typ == "review"}
		if e.typ == "" {
			e.typ = outcomes.BriefType(t)
		}
		if e.reviewer {
			if k := branchKey(t); k != "" {
				reviewers[k]++
			}
		}
		entries = append(entries, e)
	}
	sessions := make([]outcomes.BaselineSession, 0, len(entries))
	for _, e := range entries {
		// Reviewers and sessions off a feature branch have no rounds. With no
		// reviewer session at all, nothing says how often anything was
		// reviewed: no data, not 0.
		rounds := -1
		if k := branchKey(e.t); k != "" && !e.reviewer && len(reviewers) > 0 {
			rounds = reviewers[k]
		}
		sessions = append(sessions, outcomes.BaselineSession{Type: e.typ, Rounds: rounds, Transcript: e.t})
	}
	in := outcomes.BaselineInput{Records: all, Before: before, Sessions: sessions,
		Started: func(r route.Record) bool { return ran[r.ClaudeSession] }}
	if len(projects) > 0 {
		in.Selected = func(r route.Record) bool { return read[r.ClaudeSession] }
	}
	return outcomes.ComputeBaseline(in)
}

func matchesProject(folder string, projects []string) bool {
	if len(projects) == 0 {
		return true
	}
	for _, p := range projects {
		if strings.Contains(folder, p) {
			return true
		}
	}
	return false
}

// stringList is a repeatable string flag.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

// ghPR asks gh for a pull request's size and state.
func ghPR(url string) (outcomes.PR, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "pr", "view", url, "--json", "additions,deletions,changedFiles,state").Output()
	if err != nil {
		return outcomes.PR{}, false
	}
	return parsePR(out)
}

// parsePR reads the JSON of gh pr view --json additions,deletions,changedFiles,state.
func parsePR(out []byte) (outcomes.PR, bool) {
	var v struct {
		Additions, Deletions, ChangedFiles int
		State                              string
	}
	if json.Unmarshal(out, &v) != nil {
		return outcomes.PR{}, false
	}
	return outcomes.PR{Additions: v.Additions, Deletions: v.Deletions, Files: v.ChangedFiles, Merged: v.State == "MERGED"}, true
}
