package hooks

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// mergeWorld is a qm up project with workers whose folders exist, and a
// Claude folder for their transcripts.
type mergeWorld struct {
	cfg    config.Config
	claude string
	dir    string
	upID   string // the project the workers record
}

func newMergeWorld(t *testing.T) *mergeWorld {
	t.Helper()
	w := &mergeWorld{cfg: setup(t), claude: t.TempDir(), dir: t.TempDir(), upID: "proj1"}
	t.Setenv("CLAUDE_CONFIG_DIR", w.claude)
	t.Setenv("QM_PROJECT_ID", "proj1")
	return w
}

// worker records worker name on branch, with a worktree checked out on it
// (unless keepFolder is false) and a transcript whose pr-link names pull
// request number in repo (0 for no link).
func (w *mergeWorld) worker(t *testing.T, name, branch string, number int, repo string, keepFolder bool) string {
	t.Helper()
	wt := filepath.Join(w.dir, name)
	if keepFolder {
		gitdir := filepath.Join(w.dir, name+".gitdir")
		for dir, content := range map[string]string{wt: "", gitdir: ""} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			_ = content
		}
		if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.checkout(t, name, branch)
	}
	sid := "sess-" + name
	err := declog.Append(route.Record{Time: time.Now().UTC(), Kind: "worker", Name: name, Branch: branch, Cwd: wt, UpProject: w.upID, ClaudeSession: sid})
	if err != nil {
		t.Fatal(err)
	}
	body := "{\"type\":\"user\",\"message\":{\"content\":\"hello\"}}\n"
	if number > 0 {
		b, err := os.ReadFile(filepath.Join("testdata", "pr-link-transcript.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		body = strings.NewReplacer("@SID@", sid, "@NUMBER@", strconv.Itoa(number), "@REPO@", repo, "@HOST@", "github.com").Replace(string(b))
	}
	dir := filepath.Join(w.claude, "projects", "p")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return wt
}

// checkout puts the worktree of worker name on branch.
func (w *mergeWorld) checkout(t *testing.T, name, branch string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name+".gitdir", "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// merged fires merge-note after Bash command cmd in cwd, with response.
func (w *mergeWorld) merged(t *testing.T, cmd, cwd string, response any) string {
	t.Helper()
	in := map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "cwd": cwd, "tool_input": map[string]any{"command": cmd}}
	if response != nil {
		in["tool_response"] = response
	}
	return string(fireInput(t, w.cfg, "merge-note", in))
}

var okResponse = map[string]any{"stdout": "", "stderr": "", "interrupted": false}

func TestMergeNoteNamesTheWorkerOnABranch(t *testing.T) {
	w := newMergeWorld(t)
	w.worker(t, "w1", "feature-x", 0, "", true)
	w.worker(t, "w2", "feature-y", 0, "", true)
	out := w.merged(t, "gh pr merge feature-x --squash", w.dir, okResponse)
	if !strings.Contains(out, "qm finish w1") || strings.Contains(out, "w2") {
		t.Errorf("out %s", out)
	}
	if got := decode(t, []byte(out)).HookSpecificOutput["hookEventName"]; got != "PostToolUse" {
		t.Errorf("event %v", got)
	}
}

func TestMergeNoteReadsThePullRequestLink(t *testing.T) {
	w := newMergeWorld(t)
	w.worker(t, "w1", "feature-x", 7, "o/r", true)
	w.worker(t, "w2", "feature-y", 8, "o/r", true)
	for _, cmd := range []string{"gh pr merge 7 --squash --delete-branch", "cd /x && gh pr merge 7 -R o/r", "rtk gh pr merge 7", "gh pr merge https://github.com/o/r/pull/7"} {
		if out := w.merged(t, cmd, w.dir, okResponse); !strings.Contains(out, "qm finish w1") {
			t.Errorf("%q: out %s", cmd, out)
		}
	}
	// The same number in another repository is another pull request.
	for _, cmd := range []string{"gh pr merge 7 --repo other/r", "gh pr merge https://github.com/other/r/pull/7"} {
		if out := w.merged(t, cmd, w.dir, okResponse); out != "" {
			t.Errorf("%q: out %s", cmd, out)
		}
	}
}

func TestMergeNoteReadsTheFolder(t *testing.T) {
	w := newMergeWorld(t)
	wt := w.worker(t, "w1", "feature-x", 0, "", true)
	w.worker(t, "w2", "feature-y", 0, "", true)
	if out := w.merged(t, "gh pr merge --squash", filepath.Join(wt, "sub"), okResponse); !strings.Contains(out, "qm finish w1") {
		t.Errorf("out %s", out)
	}
	if out := w.merged(t, "gh pr merge --squash", w.dir, okResponse); out != "" {
		t.Errorf("a folder of no worker: out %s", out)
	}
}

func TestMergeNoteSaysNothingWhenItCannotTell(t *testing.T) {
	w := newMergeWorld(t)
	w.worker(t, "w1", "feature-x", 7, "o/r", true)
	w.worker(t, "w2", "feature-z", 7, "o/r", true) // the same number: two workers
	w.worker(t, "w3", "feature-gone", 9, "o/r", false)
	w.worker(t, "w4", "feature-x2", 0, "", true)
	cases := map[string]struct {
		cmd      string
		response any
	}{
		"two workers on the number":      {"gh pr merge 7", okResponse},
		"no worker on the number":        {"gh pr merge 5", okResponse},
		"worktree already gone":          {"gh pr merge 9", okResponse},
		"merge failed":                   {"gh pr merge feature-x2", "Exit code 1\nX Pull request is not mergeable"},
		"interrupted":                    {"gh pr merge feature-x2", map[string]any{"interrupted": true}},
		"no tool response":               {"gh pr merge feature-x2", nil},
		"not a merge":                    {"gh pr view feature-x2", okResponse},
		"auto merge only":                {"gh pr merge feature-x2 --auto", okResponse},
		"another tool's merge":           {"git merge feature-x2", okResponse},
		"merge named in an echo":         {"echo gh pr merge feature-x2", okResponse},
		"gh pr merge in a string":        {`echo "gh pr merge feature-x2"`, okResponse},
		"two pull requests in one merge": {"gh pr merge 7 8", okResponse},
	}
	for name, c := range cases {
		if out := w.merged(t, c.cmd, w.dir, c.response); out != "" {
			t.Errorf("%s: out %s", name, out)
		}
	}
}

func TestMergeNoteIsExactAboutWhatMerged(t *testing.T) {
	w := newMergeWorld(t)
	w.worker(t, "w1", "feature-x", 7, "o/r", true)
	for name, cmd := range map[string]string{
		"auto merge with a value":  "gh pr merge feature-x --auto=true",
		"help":                     "gh pr merge --help",
		"another command first":    "make lint || gh pr merge feature-x",
		"two merges":               "gh pr merge feature-x && gh pr merge 7",
		"merge in a substitution":  "echo $(gh pr merge feature-x)",
		"another host":             "gh pr merge https://git.example.com/o/r/pull/7",
		"a repository named":       "gh pr merge feature-x -R other/r",
		"directory not told":       "cd $SOMEWHERE && gh pr merge",
		"another directory":        "cd /nowhere && gh pr merge",
		"worker's folder, no name": "gh pr merge",
	} {
		if out := w.merged(t, cmd, w.dir, okResponse); out != "" {
			t.Errorf("%s: out %s", name, out)
		}
	}
	for name, cmd := range map[string]string{
		"a cd first":         "cd " + filepath.Join(w.dir, "w1") + " && gh pr merge --squash",
		"commands after":     "gh pr merge feature-x --squash && git pull",
		"the same host":      "gh pr merge https://github.com/o/r/pull/7",
		"a relative cd":      "cd w1 && gh pr merge",
		"a pull request URL": "gh pr merge https://github.com/o/r/pull/7 --squash",
	} {
		if out := w.merged(t, cmd, w.dir, okResponse); !strings.Contains(out, "qm finish w1") {
			t.Errorf("%s: out %s", name, out)
		}
	}
}

func TestMergeNoteSaysNothingInTheBackground(t *testing.T) {
	w := newMergeWorld(t)
	w.worker(t, "w1", "feature-x", 7, "o/r", true)
	in := map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "cwd": w.dir, "tool_response": okResponse,
		"tool_input": map[string]any{"command": "gh pr merge feature-x", "run_in_background": true}}
	if out := fireInput(t, w.cfg, "merge-note", in); len(out) != 0 {
		t.Errorf("out %s", out)
	}
}

func TestMergeNoteSaysNothingWhenTheWorkerMovedToAnotherBranch(t *testing.T) {
	w := newMergeWorld(t)
	w.worker(t, "w1", "feature-x", 7, "o/r", true)
	w.checkout(t, "w1", "feature-other")
	for _, cmd := range []string{"gh pr merge feature-x", "gh pr merge 7"} {
		if out := w.merged(t, cmd, w.dir, okResponse); out != "" {
			t.Errorf("%q: out %s", cmd, out)
		}
	}
}

func TestMergeNoteSaysNothingForAnotherProject(t *testing.T) {
	w := newMergeWorld(t)
	w.worker(t, "w1", "feature-x", 7, "o/r", true)
	t.Setenv("QM_PROJECT_ID", "other")
	if out := w.merged(t, "gh pr merge feature-x", w.dir, okResponse); out != "" {
		t.Errorf("out %s", out)
	}
}

func TestMergeNoteSilentForAWorker(t *testing.T) {
	w := newMergeWorld(t)
	w.worker(t, "w1", "feature-x", 7, "o/r", true)
	t.Setenv("QM_ROLE", "worker")
	if out := w.merged(t, "gh pr merge feature-x", w.dir, okResponse); out != "" {
		t.Errorf("out %s", out)
	}
}

func TestMergeNoteFindsTheProjectFromTheFolder(t *testing.T) {
	w := newMergeWorld(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.upID = up.ProjectID(root)
	w.worker(t, "w1", "feature-x", 0, "", true)
	// No QM_PROJECT_ID, as in a coordinator qm adopted and has not restarted:
	// the workers are told by the project of the folder.
	p := up.Project{ID: w.upID, Root: root, Workspace: "shop", Coordinator: up.Session{ID: "coord", Name: "shop-coord"}}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QM_PROJECT_ID", "")
	if out := w.merged(t, "gh pr merge feature-x --squash", root, okResponse); !strings.Contains(out, "qm finish w1") {
		t.Errorf("out %s", out)
	}
	if out := w.merged(t, "gh pr merge feature-x --squash", t.TempDir(), okResponse); out != "" {
		t.Errorf("a folder of no project: out %s", out)
	}
}
