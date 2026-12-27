package spawn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/gitcmd"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

// Worktree is a git worktree qm makes for a worker.
type Worktree struct {
	// Root is the main checkout of the repository, Path the worktree's folder.
	Root, Path string
	// Branch is the new branch, Base the name of what it starts from.
	Branch, Base string
	sha          string // Base's commit
}

// netTimeout bounds each git call that asks the remote.
const netTimeout = 2 * time.Minute

// gitRun is git's standard output in dir; a failure carries what git said.
// git asks nothing on a terminal.
func gitRun(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := gitcmd.Command(ctx, dir, args...)
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	cmd.WaitDelay = 10 * time.Second
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err := cmd.Run(); err != nil {
		if msg := oneLine(said.String()); msg != "" {
			return "", fmt.Errorf("git %s: %s: %w", args[0], msg, err)
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return out.String(), nil
}

func oneLine(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "; ")
}

// planWorktree says what worktree req.Worktree names, and refuses one that
// would reuse a folder or a branch. It fetches origin, except in a dry run,
// and makes nothing.
func planWorktree(ctx context.Context, req WorkerRequest) (*Worktree, error) {
	root, ok := claudecode.MainWorktree(req.Cwd)
	if !ok || root == "" {
		return nil, fmt.Errorf("%w: spawn: --worktree: %s is not in a git repository with a main checkout", ErrInput, req.Cwd)
	}
	w := &Worktree{Root: root, Path: filepath.Join(root, ".claude", "worktrees", req.Worktree), Branch: req.Branch, Base: req.Base}
	if w.Branch == "" {
		w.Branch = req.Worktree
	}
	if err := ownFolders(root); err != nil {
		return nil, err
	}
	switch _, err := os.Lstat(w.Path); {
	case err == nil:
		return nil, taken(w.Path)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("spawn: --worktree: %w", err)
	}
	ref := "refs/heads/" + w.Branch
	// Refused here what qm finish would not take later.
	named := gitcmd.FinishBranch(w.Branch)
	if named {
		_, err := gitRun(ctx, root, "check-ref-format", "--branch", w.Branch)
		named = err == nil
	}
	if !named {
		return nil, fmt.Errorf("%w: spawn: %q is not a branch name qm can finish", ErrInput, w.Branch)
	}
	if _, err := gitRun(ctx, root, "show-ref", "--verify", "--quiet", ref); err == nil {
		return nil, fmt.Errorf("%w: spawn: branch %s exists already, and qm reuses no branch: name another with --branch", ErrInput, w.Branch)
	}

	def := ""
	if _, err := gitRun(ctx, root, "remote", "get-url", "origin"); err == nil {
		ctx, cancel := context.WithTimeout(ctx, netTimeout)
		defer cancel()
		// Asked of origin itself: a tracking ref may be of a branch that is
		// gone, and origin/HEAD may name an earlier default.
		out, err := gitRun(ctx, root, "ls-remote", "--symref", "origin", "HEAD", ref)
		if err != nil {
			return nil, fmt.Errorf("spawn: --worktree: %w", err)
		}
		for line := range strings.SplitSeq(out, "\n") {
			value, name, _ := strings.Cut(line, "\t")
			if name == ref {
				return nil, fmt.Errorf("%w: spawn: origin has a branch %s already: name another with --branch", ErrInput, w.Branch)
			}
			if d, found := strings.CutPrefix(value, "ref: refs/heads/"); found && name == "HEAD" {
				def = d
			}
		}
		if !req.DryRun && (w.Base != "" || def != "") {
			args := []string{"fetch", "--quiet", "origin"}
			if w.Base == "" {
				// By name: a clone's fetch refspec may leave the branch out.
				args = append(args, "+refs/heads/"+def+":refs/remotes/origin/"+def)
			}
			if _, err := gitRun(ctx, root, args...); err != nil {
				return nil, fmt.Errorf("spawn: --worktree: %w", err)
			}
		}
	} else if w.Base == "" {
		return nil, fmt.Errorf("%w: spawn: %s has no remote origin: name the base with --base", ErrInput, root)
	}
	// An explicit base is read where the caller stands: HEAD is its own there.
	dir, base := req.Cwd, w.Base
	if base == "" {
		if def == "" {
			return nil, fmt.Errorf("spawn: --worktree: origin names no default branch: name the base with --base")
		}
		w.Base, dir, base = "origin/"+def, root, "refs/remotes/origin/"+def
		if req.DryRun {
			return w, nil // not fetched: the spawn takes what origin has then
		}
	}
	sha, err := gitRun(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", base+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("%w: spawn: base %s is no commit of %s", ErrInput, w.Base, root)
	}
	w.sha = strings.TrimSpace(sha)
	return w, nil
}

// ownFolders refuses a .claude or .claude/worktrees of the main checkout root
// that is not a folder of its own: a repository can track .claude as a link,
// and qm makes no worktree through one.
func ownFolders(root string) error {
	for _, d := range []string{".claude", claudeWorktrees} {
		p := filepath.Join(root, d)
		switch fi, err := os.Lstat(p); {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return fmt.Errorf("spawn: --worktree: %w", err)
		case !fi.IsDir():
			return fmt.Errorf("%w: spawn: %s is not a folder of its own (a link or a file): qm makes no worktree through it", ErrInput, p)
		}
	}
	return nil
}

// taken is the refusal of a worktree folder that is there.
func taken(path string) error {
	return fmt.Errorf("%w: spawn: %s exists already, and qm reuses no worktree: take another --worktree name", ErrInput, path)
}

// add makes the worktree and its branch, in a folder it makes itself.
func (w *Worktree) add(ctx context.Context) error {
	if err := ownFolders(w.Root); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.Path), 0o755); err != nil {
		return fmt.Errorf("spawn: --worktree: %w", err)
	}
	// Fails when the folder is there, an empty one too, which git would take.
	if err := os.Mkdir(w.Path, 0o755); errors.Is(err, fs.ErrExist) {
		return taken(w.Path)
	} else if err != nil {
		return fmt.Errorf("spawn: --worktree: %w", err)
	}
	made, err := os.Lstat(w.Path)
	if err != nil {
		return fmt.Errorf("spawn: --worktree: %w", err)
	}
	_, err = gitRun(ctx, w.Root, "worktree", "add", "--quiet", "--no-track", "-b", w.Branch, w.Path, w.sha)
	if err == nil {
		return nil
	}
	// The folder made above goes when git left it empty: that very folder
	// only, and only as a folder (rmdir takes no file and no full folder).
	if now, lerr := os.Lstat(w.Path); lerr == nil && now.IsDir() && os.SameFile(made, now) {
		_ = syscall.Rmdir(w.Path)
	}
	return fmt.Errorf("%w; %s", err, w.found(context.WithoutCancel(ctx)))
}

// found says what a failed git worktree add left, each thing by itself, and
// how to remove it.
func (w *Worktree) found(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, netTimeout)
	defer cancel()
	var said, remove []string
	folder, other := false, false
	switch fi, err := os.Lstat(w.Path); {
	case errors.Is(err, fs.ErrNotExist):
		said = []string{"the folder is not there: " + w.Path}
	case err != nil:
		said = []string{"the folder was not looked at: " + w.Path}
	case fi.IsDir():
		folder, said = true, []string{"the folder is there: " + w.Path}
	default:
		other, said = true, []string{w.Path + " is there and is no folder"}
	}
	listed := false
	switch out, err := gitRun(ctx, w.Root, "worktree", "list", "--porcelain", "-z"); {
	case err != nil:
		said = append(said, "the worktrees were not listed")
	case slices.Contains(strings.Split(out, "\x00"), "worktree "+w.Path):
		listed = true
		if !other {
			remove = append(remove, w.removeFolder())
		}
		said = append(said, "git lists it as a worktree")
	default:
		said = append(said, "git lists no worktree there")
	}
	switch out, err := gitRun(ctx, w.Root, "for-each-ref", "--format=%(refname)", "refs/heads/"+w.Branch); {
	case err != nil:
		said = append(said, "branch "+w.Branch+" was not looked up")
	case slices.Contains(strings.Split(out, "\n"), "refs/heads/"+w.Branch):
		remove = append(remove, w.removeBranch())
		said = append(said, "branch "+w.Branch+" is there")
	default:
		said = append(said, "branch "+w.Branch+" is not there")
	}
	msg := strings.Join(said, ", ")
	if len(remove) > 0 {
		msg += "; if this spawn made what is there, remove it with: " + strings.Join(remove, " && ")
	}
	if folder && !listed {
		msg += "; the folder is no worktree git lists: look at it before you remove it"
	}
	return msg
}

// removeFolder and removeBranch are the commands that remove the worktree and
// its branch by hand; neither forces.
func (w *Worktree) removeFolder() string {
	return fmt.Sprintf("git -C %s worktree remove %s", launch.Quote(w.Root), launch.Quote(w.Path))
}

func (w *Worktree) removeBranch() string {
	return fmt.Sprintf("git -C %s branch -d %s", launch.Quote(w.Root), launch.Quote(w.Branch))
}

// removal says how to remove the worktree and its branch by hand.
func (w *Worktree) removal() string {
	return fmt.Sprintf("remove it with: %s && %s", w.removeFolder(), w.removeBranch())
}

// left adds to the error of a spawn that failed after the worktree was made
// that it is there; qm removes nothing itself. A worker that started (running)
// has it, and nothing is added.
func (w *Worktree) left(err error, running bool) error {
	switch {
	case running:
		return err
	case errors.Is(err, launch.ErrMaybeStarted):
		return fmt.Errorf("%w; the worktree %s (branch %s) is there and the worker may run in it; if no session does, %s", err, w.Path, w.Branch, w.removal())
	}
	return fmt.Errorf("%w; the worktree %s (branch %s) is there; %s", err, w.Path, w.Branch, w.removal())
}

// includeMax is the most qm reads of includeFile.
const includeMax = 1 << 20

// includeFile lists, by Claude Code's convention, the ignored files of the
// main checkout that a new worktree needs: at the repository's root, in
// .gitignore syntax.
const includeFile = ".worktreeinclude"

// claudeWorktrees is where Claude Code and qm make worktrees, in the main
// checkout: nothing in it is copied into another.
const claudeWorktrees = ".claude/worktrees"

// cloneFile copies src, a file, link or folder, to dst, which does not exist,
// sharing the disk blocks until one changes where the file system can. A
// variable for the tests.
var cloneFile = func(ctx context.Context, src, dst string) error {
	bin, share := "cp", "--reflink=auto"
	if runtime.GOOS == "darwin" {
		// The system's cp: a GNU cp earlier in PATH reads -c otherwise.
		bin, share = "/bin/cp", "-c"
	}
	out, err := exec.CommandContext(ctx, bin, "-R", "-P", "-p", share, src, dst).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w", oneLine(string(out)), err)
	}
	return nil
}

// readInclude reads includeFile: a regular file of the checkout itself, at
// most includeMax bytes; no link and no pipe.
func readInclude(file string) ([]byte, error) {
	fi, err := os.Lstat(file)
	switch {
	case err != nil:
		return nil, err
	case !fi.Mode().IsRegular():
		return nil, errors.New("it is not a regular file")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readBounded(f)
}

// readBounded reads r to its end, and refuses more than includeMax bytes,
// reading no further than the first byte past them.
func readBounded(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, includeMax+1))
	switch {
	case err != nil:
		return nil, err
	case len(b) > includeMax:
		return nil, errors.New("it is over 1 MiB")
	}
	return b, nil
}

// sameContent writes text to a new file for git to read, so that git matches
// with the patterns qm read.
func sameContent(text []byte) (string, error) {
	f, err := os.CreateTemp("", "qm-worktreeinclude-*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(text)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// copyIncluded copies into the new worktree dst what includeFile of the main
// checkout root names: the files git matches with its patterns that are also
// ignored and not tracked. A folder that git lists as one ignored entry, by
// those patterns and by the repository's own, is copied in one call; the rest
// file by file. It returns a line for each thing not copied whole; none stops
// the spawn.
func copyIncluded(ctx context.Context, root, dst string) (notes []string) {
	text, err := readInclude(filepath.Join(root, includeFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	failed := func(err error) []string {
		return append(notes, fmt.Sprintf("%s: nothing was copied: %v", includeFile, err))
	}
	if err != nil {
		return failed(err)
	}
	include, err := sameContent(text)
	if err != nil {
		return failed(err)
	}
	defer func() { _ = os.Remove(include) }()
	// Each entry is a file, a link, or with a final / a folder git lists as
	// one: another repository, or with --directory an ignored folder.
	list := func(args ...string) (map[string]bool, error) {
		out, err := gitRun(ctx, root, append([]string{"ls-files", "-z"}, args...)...)
		set := map[string]bool{}
		for e := range strings.SplitSeq(out, "\x00") {
			if e != "" {
				set[e] = true
			}
		}
		return set, err
	}
	var sets [6]map[string]bool
	for i, args := range [][]string{
		{"-c"}, {"-o"},
		{"-o", "-i", "--exclude-from=" + include},
		{"-o", "-i", "--exclude-standard"},
		{"-o", "-i", "--directory", "--exclude-from=" + include},
		{"-o", "-i", "--directory", "--exclude-standard"},
	} {
		if sets[i], err = list(args...); err != nil {
			return failed(err)
		}
	}
	tracked, others, matched, ignored := sets[0], sets[1], sets[2], sets[3]
	matchedDirs, ignoredDirs := sets[4], sets[5]

	// git matches no tracked file and nothing outside; a line that names one
	// is said.
	for line := range strings.SplitSeq(string(text), "\n") {
		line = strings.TrimRight(line, " \t\r")
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!"):
		case slices.Contains(strings.Split(line, "/"), ".."):
			notes = append(notes, fmt.Sprintf("%s: %q leaves the repository: nothing is copied for it", includeFile, line))
		case !strings.ContainsAny(line, `*?[\`) && tracked[strings.Trim(line, "/")]:
			notes = append(notes, fmt.Sprintf("%s: %q is tracked: the worktree has it from its base", includeFile, line))
		}
	}

	top := resolved(root)
	selected := map[string]bool{}
	for _, e := range slices.Sorted(maps.Keys(matched)) {
		name := strings.TrimSuffix(e, "/")
		if !ignored[e] || name == claudeWorktrees || strings.HasPrefix(name, claudeWorktrees+"/") {
			continue
		}
		if why := refused(top, filepath.Join(root, name), name != e); why != "" {
			notes = append(notes, fmt.Sprintf("%s was not copied: %s", name, why))
			continue
		}
		selected[e] = true
	}
	// A folder with anything that is not selected is not copied whole, though
	// git lists it as one.
	partial := map[string]bool{}
	for _, set := range []map[string]bool{tracked, others} {
		for e := range set {
			if selected[e] {
				continue
			}
			for d := path.Dir(strings.TrimSuffix(e, "/")); d != "." && !partial[d]; d = path.Dir(d) {
				partial[d] = true
			}
		}
	}
	targets := map[string]bool{}
	for e := range selected {
		t := strings.TrimSuffix(e, "/")
		for d := path.Dir(t); d != "."; d = path.Dir(d) {
			if matchedDirs[d+"/"] && ignoredDirs[d+"/"] && !partial[d] && !exists(filepath.Join(dst, d)) {
				t = d
			}
		}
		targets[t] = true
	}
	inner := resolved(dst)
	for _, t := range slices.Sorted(maps.Keys(targets)) {
		to := filepath.Join(dst, t)
		var why string
		switch {
		case exists(to):
			why = "the worktree has it from its base"
		case !within(resolved(filepath.Dir(to)), inner):
			why = "its folder in the worktree is a link that leads out of it"
		default:
			err := os.MkdirAll(filepath.Dir(to), 0o755)
			if err == nil {
				if err = cloneFile(ctx, filepath.Join(root, t), to); err != nil && exists(to) {
					notes = append(notes, fmt.Sprintf("the copy of %s failed part way: %s may be incomplete; remove it or install again: %s", t, to, oneLine(err.Error())))
					continue
				}
			}
			if err != nil {
				why = oneLine(err.Error())
			}
		}
		if why != "" {
			notes = append(notes, fmt.Sprintf("%s was not copied: %s", t, why))
		}
	}
	return notes
}

// refused says why file, an ignored entry of the checkout whose resolved
// folder is top, is not copied; "" when it is. repo: git lists it as another
// repository.
func refused(top, file string, repo bool) string {
	if repo {
		if fi, err := os.Lstat(filepath.Join(file, ".git")); err == nil && fi.Mode().IsRegular() {
			return "it is a worktree or submodule of a git repository, which a copy would share"
		}
	}
	if fi, err := os.Lstat(file); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		if to, err := filepath.EvalSymlinks(file); err != nil || !within(to, top) {
			return "it is a link that leads out of the repository"
		}
	}
	return ""
}

func exists(file string) bool {
	_, err := os.Lstat(file)
	return err == nil
}

// within says whether file is dir or below it.
func within(file, dir string) bool {
	return file == dir || strings.HasPrefix(file, dir+string(filepath.Separator))
}

// resolved is dir with symlinks resolved as far as it exists.
func resolved(dir string) string {
	rest := ""
	for d := dir; ; d = filepath.Dir(d) {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(r, rest)
		}
		if filepath.Dir(d) == d {
			return dir
		}
		rest = filepath.Join(filepath.Base(d), rest)
	}
}
