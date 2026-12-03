package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/outcomes"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/transcript"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// prLinkTail is how much of a worker's transcript mergeNote reads from its
// end for the pull request links: Claude Code writes them again with every
// turn, so the last turns hold them.
const prLinkTail = 512 << 10

// mergeNote is the coordinator's note after a command that merged a pull
// request: when exactly one worker of the project is on that pull request,
// the note names it and says qm finish NAME. It needs no network: the pull
// request is told from the branch the command names, the folder it runs in,
// or its number against the pull request links Claude Code wrote into the
// workers' transcripts. With none or several workers on it, or any doubt,
// it says nothing. A wrong note costs little: qm finish proves the merge
// itself before it acts.
func mergeNote(c *call) (result, error) {
	cmd, _ := c.in.ToolInput["command"].(string)
	if c.in.ToolName != "Bash" || c.in.HookEventName != "PostToolUse" || !toolSucceeded(c.in.ToolResponse) {
		return result{}, nil
	}
	if bg, _ := c.in.ToolInput["run_in_background"].(bool); bg {
		return result{}, nil // it has not run to its end
	}
	target, ok := ghMergeTarget(cmd, c.in.CWD)
	if !ok {
		return result{}, nil
	}
	recs, err := declog.Read(time.Time{})
	if err != nil {
		return result{}, err
	}
	var matches []route.Record
	for _, r := range newestWorkers(recs, projectID(c.in.CWD), project(c.in.CWD)) {
		if worktreeBranch(r.Cwd) != r.Branch {
			continue // qm finish has nothing of it to clean up, or it is on another branch now
		}
		if target.matches(r) {
			matches = append(matches, r)
		}
	}
	if len(matches) != 1 {
		return result{}, nil
	}
	r := matches[0]
	return result{note: fmt.Sprintf("Worker %s works on the branch %s of the pull request just merged: qm finish %s closes its tab and removes its worktree and branches once it proves the merge.", r.Name, r.Branch, r.Name)}, nil
}

// projectID is the qm up project of the coordinator's folder: QM_PROJECT_ID's
// when set (a coordinator qm up started), else the one qm finish would find
// from the folder (an adopted coordinator, or one in a linked worktree).
func projectID(cwd string) string {
	id, _ := projectIDFor(cwd)
	return id
}

// projectIDFor is projectID with the error that kept it from finding the
// folder's project (an unreadable state file), for a rule that logs it. A
// folder of no project is no error: the id is empty.
func projectIDFor(cwd string) (string, error) {
	if id := os.Getenv("QM_PROJECT_ID"); id != "" {
		return id, nil
	}
	if cwd == "" {
		return "", nil
	}
	p, ok, err := up.ProjectFor(cwd)
	if err != nil || !ok {
		return "", err
	}
	return p.ID, nil
}

// toolSucceeded says whether a Bash tool_response shows a command that ran
// to its end: an object that is not marked interrupted. A failed command is
// reported as a string (PostToolUseFailure) and an absent response says
// nothing.
func toolSucceeded(raw json.RawMessage) bool {
	var resp struct {
		Interrupted bool `json:"interrupted"`
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &resp) != nil {
		return false
	}
	return !resp.Interrupted
}

// newestWorkers are the project's workers, the newest record of each name:
// those of the qm up project id, else those spawned in the repository root.
func newestWorkers(recs []route.Record, id, root string) []route.Record {
	newest := map[string]route.Record{}
	for _, r := range recs {
		if r.Kind != "worker" || r.Name == "" || r.Branch == "" {
			continue
		}
		if id != "" && r.UpProject != id || id == "" && (root == "" || r.Project != root) {
			continue
		}
		if old, ok := newest[r.Name]; !ok || !r.Time.Before(old.Time) {
			newest[r.Name] = r
		}
	}
	var out []route.Record
	for _, name := range slices.Sorted(maps.Keys(newest)) {
		out = append(out, newest[name])
	}
	return out
}

// worktreeBranch is the branch checked out in the linked worktree dir, ""
// when dir is no worktree (any more), has none checked out, or cannot be read.
func worktreeBranch(dir string) string {
	if dir == "" {
		return ""
	}
	gitdir := filepath.Join(dir, ".git")
	if b, err := os.ReadFile(gitdir); err == nil { // a linked worktree's .git is a file
		rest, found := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !found {
			return ""
		}
		gitdir = strings.TrimSpace(rest)
	}
	head, err := os.ReadFile(filepath.Join(gitdir, "HEAD"))
	if err != nil {
		return ""
	}
	ref, found := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: refs/heads/")
	if !found {
		return ""
	}
	return ref
}

// mergeTarget is what a gh pr merge command names of its pull request:
// number (0 for none), the repository when the command says it, branch.
type mergeTarget struct {
	number int
	// repo is the repository the command names (owner/name, a URL's or
	// --repo's), host its host when a URL names one.
	repo, host string
	branch     string
	// dir is the folder the merge ran in: the command's, after the cd
	// commands before it; "" when it cannot be told.
	dir string
}

// matches says whether worker record r is on the pull request: its branch is
// the one named; or its folder holds the command's (nothing named); or a
// pull request link in its transcript has the number, in the repository
// when the command names one.
func (t mergeTarget) matches(r route.Record) bool {
	if t.branch != "" || t.number == 0 {
		// Which repository the worker is in is not recorded: a named one is
		// not told from the project's.
		if t.repo != "" {
			return false
		}
		if t.branch != "" {
			return r.Branch == t.branch
		}
		return t.dir != "" && r.Cwd != "" && within(t.dir, r.Cwd)
	}
	cc, err := outcomes.DefaultClaude()
	if err != nil || r.ClaudeSession == "" {
		return false
	}
	path, err := cc.TranscriptPath(r.ClaudeSession)
	if err != nil || path == "" {
		return false
	}
	lines, err := transcript.TailLines(path, prLinkTail)
	if err != nil {
		return false
	}
	for _, l := range lines {
		if !bytes.Contains(l, []byte(`"pr-link"`)) {
			continue
		}
		var link struct {
			Type       string `json:"type"`
			PRNumber   int    `json:"prNumber"`
			Repository string `json:"prRepository"`
			URL        string `json:"prUrl"`
		}
		if json.Unmarshal(l, &link) != nil || link.Type != "pr-link" || link.PRNumber != t.number {
			continue
		}
		if t.repo != "" && !strings.EqualFold(link.Repository, t.repo) {
			continue
		}
		if u, err := url.Parse(link.URL); t.host != "" && (err != nil || !strings.EqualFold(u.Host, t.host)) {
			continue
		}
		return true
	}
	return false
}

// within says whether folder dir is root or below it.
func within(dir, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ghMergeTarget finds the gh pr merge in a Bash command run in cwd and reads
// the pull request it names. ok is false unless the command runs exactly one
// merge now, directly: not --auto, no --help, not in a substitution, and
// after nothing but cd commands. It reads each simple command of the command
// as the launch gate does, and a gh behind rtk. Commands after the merge are
// allowed: a merge that fails ends an && chain, which then never gets here.
func ghMergeTarget(cmd, cwd string) (t mergeTarget, ok bool) {
	for _, r := range []reading{readDocs, readDocsInParens} {
		if t, ok = r.ghMerge(cmd, cwd); ok {
			return t, true
		}
	}
	return mergeTarget{}, false
}

func (r reading) ghMerge(cmd, cwd string) (mergeTarget, bool) {
	segs, subs, joins := r.parseJoined(cmd)
	var found mergeTarget
	n := 0
	dir := cwd
	for i, seg := range segs {
		if joins[i].array {
			continue
		}
		w := launchWords(seg)
		if len(w) > 0 && commandName(w[0]) == "rtk" {
			w = w[1:]
		}
		if len(w) == 0 {
			continue
		}
		switch commandName(w[0]) {
		case "gh":
			if len(w) > 2 && w[1] == "pr" && w[2] == "merge" {
				n++
				t, ok := mergeArgs(w[1:])
				if !ok {
					return mergeTarget{}, false
				}
				t.dir = dir
				found = t
			}
		case "cd":
			if n == 0 {
				dir = cdTo(dir, w[1:])
			}
		default:
			if n == 0 {
				return mergeTarget{}, false // it may decide whether the merge runs
			}
		}
	}
	if n != 1 || slices.ContainsFunc(subs, func(s string) bool { _, ok := r.ghMerge(s, cwd); return ok }) {
		return mergeTarget{}, false
	}
	return found, true
}

// cdTo is the folder after cd args from dir; "" when it cannot be told (a
// variable, ~ or a command's output, or cd -).
func cdTo(dir string, args []string) string {
	for len(args) > 0 && (args[0] == "-P" || args[0] == "-L" || args[0] == "--") {
		args = args[1:]
	}
	if dir == "" || len(args) != 1 || strings.ContainsAny(args[0], "$~`") || args[0] == "-" {
		return ""
	}
	if filepath.IsAbs(args[0]) {
		return filepath.Clean(args[0])
	}
	return filepath.Join(dir, args[0])
}

// mergeValueFlags are gh pr merge's flags that take the next word as value.
var mergeValueFlags = map[string]bool{
	"-R": true, "--repo": true, "-b": true, "--body": true, "-F": true, "--body-file": true,
	"-t": true, "--subject": true, "-A": true, "--author-email": true, "--match-head-commit": true,
}

var (
	prURL      = regexp.MustCompile(`^https://[^/]+/([^/]+/[^/]+)/pull/(\d+)(?:[/?#].*)?$`)
	prNumber   = regexp.MustCompile(`^#?(\d+)$`)
	repoFormat = regexp.MustCompile(`^[^/\s]+/[^/\s]+$`)
)

// mergeArgs reads the words after gh: pr merge, then its flags and the one
// pull request it names (a number, a URL or a branch).
func mergeArgs(args []string) (t mergeTarget, ok bool) {
	if len(args) < 2 || args[0] != "pr" || args[1] != "merge" {
		return mergeTarget{}, false
	}
	args = args[2:]
	arg := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		flag, value, valued := strings.Cut(a, "=")
		switch {
		case flag == "--auto" || flag == "--disable-auto" || flag == "-h" || flag == "--help":
			return mergeTarget{}, false // it merges later, or not at all, or prints help
		case flag == "-R" || flag == "--repo":
			if !valued && i+1 < len(args) {
				value = args[i+1]
				i++
			}
			if repoFormat.MatchString(value) {
				t.repo = value
			}
		case mergeValueFlags[flag]:
			if !valued {
				i++
			}
		case strings.HasPrefix(a, "-"):
		case arg == "":
			arg = a
		default:
			return mergeTarget{}, false // more than one: not gh's form
		}
	}
	switch m := prURL.FindStringSubmatch(arg); {
	case m != nil:
		t.repo = m[1]
		if u, err := url.Parse(arg); err == nil {
			t.host = u.Host
		}
		t.number, _ = strconv.Atoi(m[2])
	case prNumber.MatchString(arg):
		t.number, _ = strconv.Atoi(prNumber.FindStringSubmatch(arg)[1])
	case arg != "":
		// gh also takes owner:branch.
		_, t.branch, _ = cutLast(arg, ":")
	}
	return t, true
}

// cutLast cuts s around the last sep; without one, the whole of s is after.
func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return "", s, false
}
