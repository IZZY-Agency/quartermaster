package up

// What qm clean needs beside the code of qm finish: what it lists, whether it
// may prune a repository's worktree entries, and the removal of the folders of
// old reviews, which no other command does.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/spawn"
)

// ExtraWorktrees are the worktrees of the projects as qm disk reports them, and
// for each repository looked at what a prune there would do.
func (d Disk) ExtraWorktrees(ctx context.Context) (there DiskGroup, repos []GonePrune) {
	l := d.look()
	l.findRepos(ctx)
	l.findWorktrees()
	there = l.worktrees(ctx)
	for _, r := range l.repos {
		repos = append(repos, l.prune(ctx, r))
	}
	return there, repos
}

// GonePrune is what git worktree prune would do in the repository whose main
// checkout is Main: Entries are those whose folder is gone. Why says why the
// prune stays the user's to run, "" when qm clean --yes runs it: git takes all
// of a repository's entries at once, so one reason is enough.
type GonePrune struct {
	Main    string
	Entries GoneEntries
	Why     string
	listed  []string
}

// GoneEntry is an entry by its folder, as git lists it, and as qm names it.
type GoneEntry struct{ Path, Name string }

// GoneEntries are the entries of one repository.
type GoneEntries []GoneEntry

// String names them in one line.
func (g GoneEntries) String() string {
	names := make([]string, len(g))
	for i, e := range g {
		names[i] = e.Name
	}
	return strings.Join(names, ", ")
}

// Lists says whether the repository had an entry of the folder path.
func (p GonePrune) Lists(path string) bool { return slices.Contains(p.listed, path) }

// PruneOf lists the worktrees of the repository at main and says what a prune
// there would do. run must change nothing (ExecRead).
func PruneOf(ctx context.Context, run DirRunner, main string) (GonePrune, error) {
	wts, err := worktrees(ctx, run, main)
	if err == nil && len(wts) == 0 {
		err = errors.New("git lists no worktree")
	}
	if err != nil {
		return GonePrune{}, err
	}
	return pruneOf(ctx, run, wts), nil
}

// pruneOf is PruneOf of the listed worktrees wts, the main checkout first.
func pruneOf(ctx context.Context, run DirRunner, wts []worktree) GonePrune {
	p := GonePrune{Main: wts[0].Path}
	admins := sync.OnceValue(func() adminDirs { return adminFolders(ctx, run, p.Main) })
	for _, w := range wts {
		p.listed = append(p.listed, w.Path)
		if !w.Prunable {
			continue
		}
		var why string
		if entryGone(w) {
			name := w.Path
			if w.Branch == "" {
				name += " (was at " + short(w.Head) + ", on no branch)"
			}
			p.Entries = append(p.Entries, GoneEntry{w.Path, name})
			why = couldLose(ctx, run, p.Main, w, admins)
		} else {
			why = "`git worktree prune` would forget " + w.Path + " too, whose folder is there"
		}
		if p.Why == "" {
			p.Why = why
		}
	}
	// The prune also deletes folders that no listed entry stands for.
	if len(p.Entries) > 0 && p.Why == "" {
		p.Why = admins().unlisted
	}
	return p
}

// couldLose says what forgetting the entry w, whose folder is gone, could lose;
// "" for nothing. The prune deletes the folder git keeps for it, so that may
// hold nothing that is not elsewhere, and what was not looked at counts as
// held only there.
func couldLose(ctx context.Context, run DirRunner, main string, w worktree, admins func() adminDirs) string {
	if onRemovable(w.Path) {
		return w.Path + " is where removable disks are mounted, and its disk may only be disconnected"
	}
	if w.Branch == "" {
		out, err := run(ctx, main, "git", "for-each-ref", "--contains", w.Head, "--count=1", "refs/heads", "refs/remotes", "refs/tags")
		if err != nil || len(bytes.TrimSpace(out)) == 0 {
			return w.Path + " was at " + short(w.Head) + " on no branch, and no branch, remote branch or tag contains that commit: a prune would lose it"
		}
	}
	return adminHolds(ctx, run, main, w.Path, admins().of[filepath.Clean(w.Path)])
}

// adminDirs are the folders git keeps of the linked worktrees of a repository:
// of holds them by the worktree's folder as each one's gitdir file names it, and
// unlisted says why one of them has no entry of its own in git's list, "" when
// each has.
type adminDirs struct {
	of       map[string][]string
	unlisted string
}

// adminFolders reads them for the repository at main; none when they were not
// read.
func adminFolders(ctx context.Context, run DirRunner, main string) (dirs adminDirs) {
	out, err := run(ctx, main, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	common := gitLine(out)
	if err != nil || !filepath.IsAbs(common) {
		return dirs
	}
	all := filepath.Join(common, "worktrees")
	entries, err := os.ReadDir(all)
	if err != nil {
		return dirs
	}
	dirs.of = map[string][]string{}
	for _, e := range entries {
		admin := filepath.Join(all, e.Name())
		b, err := os.ReadFile(filepath.Join(admin, "gitdir"))
		file := strings.TrimRight(string(b), "\r\n")
		if err != nil || file == "" {
			dirs.unlisted = "git keeps " + admin + " and does not list it: a prune would delete it, with what it holds"
			continue
		}
		if !filepath.IsAbs(file) {
			file = filepath.Join(admin, file)
		}
		dir := filepath.Dir(file)
		if dirs.of[dir] = append(dirs.of[dir], admin); len(dirs.of[dir]) > 1 {
			dirs.unlisted = "git keeps two folders for " + dir + ": a prune would delete one, with what it holds"
		}
	}
	return dirs
}

// adminWork are the files of a linked worktree's folder in git that hold work,
// and what each holds.
var adminWork = []struct{ name, holds string }{
	{"modules", "submodule repositories"},
	{"rebase-merge", "a rebase in progress"},
	{"rebase-apply", "a rebase in progress"},
	{"MERGE_AUTOSTASH", "the changes a merge stashed"},
	// The commits they name may have no other name.
	{"MERGE_HEAD", "a merge in progress"},
	{"CHERRY_PICK_HEAD", "a cherry-pick in progress"},
}

// adminHolds says what the folders git keeps for the entry of the folder path
// hold that the prune would delete: those of adminWork, refs of the worktree's
// own, and its index.
func adminHolds(ctx context.Context, run DirRunner, main, path string, admins []string) string {
	unread := "the folder git keeps for " + path + " was not read: it may hold work that is nowhere else"
	if len(admins) == 0 {
		return unread
	}
	for _, admin := range admins {
		for _, w := range adminWork {
			file := filepath.Join(admin, w.name)
			switch _, err := os.Lstat(file); {
			case err == nil:
				return "the folder git keeps for " + path + " holds " + w.holds + " (" + file + "): a prune would delete it"
			case !errors.Is(err, fs.ErrNotExist):
				return unread
			}
		}
		refs, err := run(ctx, main, "git", "--git-dir="+admin, "for-each-ref", "--count=1", "--format=%(refname)", "refs/worktree", "refs/bisect", "refs/rewritten")
		if err != nil {
			return unread
		}
		if ref := gitLine(refs); ref != "" {
			return path + " has refs of its own (" + ref + "): a prune would delete them"
		}
		// Exit 1 says the index differs from HEAD.
		_, err = run(ctx, main, "git", "--git-dir="+admin, "diff-index", "--cached", "--quiet", "--ignore-submodules=none", "HEAD", "--")
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == 1:
			return path + " has staged changes: a prune would delete the index that holds them"
		case err != nil:
			return "the index git keeps for " + path + " was not compared with its commit: it may hold staged changes"
		}
	}
	return ""
}

// onRemovable says whether path lies where removable disks are mounted.
func onRemovable(path string) bool {
	return slices.ContainsFunc([]string{"/Volumes/", "/media/", "/mnt/", "/run/media/"},
		func(dir string) bool { return strings.HasPrefix(path, dir) })
}

// jobFile is the name of a review's job file.
const jobFile = "job.json"

// beforeReviewRemoval runs between the line that a review folder is being
// removed and the last look at it; tests use it.
var beforeReviewRemoval = func(id string) {}

// OldReviews removes the folders of finished reviews last written more than
// Days days ago (0: none goes) and whose job names one of Projects, by id, or
// with All whatever project it names, or none. Dir is the reviews folder. With
// DryRun nothing is removed.
type OldReviews struct {
	Dir      string
	Days     int
	Now      time.Time
	DryRun   bool
	Projects []string
	All      bool
	Say      func(line string)
}

// Remove removes them, and says each before and after, or why it is left.
// removed is what went, or with DryRun would; stayed says one that was to go
// did not. Everything is read and removed through the reviews folder, held
// open, and each review's own.
func (o OldReviews) Remove() (removed Usage, stayed bool) {
	if o.Days <= 0 {
		o.Say("review folders are left: clean.reviews_days is 0")
		return removed, false
	}
	reviews, err := openReviews(o.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return removed, false
	}
	if err != nil {
		o.Say(fmt.Sprintf("review folders are left: %s: %v", o.Dir, err))
		return removed, false
	}
	defer func() { _ = reviews.Close() }()
	entries, err := fs.ReadDir(reviews.FS(), ".")
	if err != nil {
		o.Say(fmt.Sprintf("review folders are left: not every one was listed: %v", err))
		return removed, false
	}
	young, unread, nobodys, went := 0, 0, 0, 0
	for _, e := range entries {
		if !isReview(e) {
			continue
		}
		id := e.Name()
		left := func(why any) { o.Say(fmt.Sprintf("left review folder %s: %v", id, why)) }
		r, err := openReview(reviews, id)
		if err != nil {
			left(err)
			continue
		}
		func() {
			defer r.pad.Close() //nolint:errcheck // only read
			var size Usage
			var isYoung bool
			job, err := r.job()
			switch {
			case err != nil:
				unread++
				return
			case o.All:
			case job.UpProject == "":
				nobodys++
				return
			case !slices.Contains(o.Projects, job.UpProject):
				return
			}
			goes := func() {
				removed = removed.Plus(size)
				if job.UpProject == "" {
					went++
				}
			}
			size, isYoung, err = o.ended(r, id)
			switch {
			case isYoung:
				young++
				return
			case err != nil:
				left(err)
				return
			case o.DryRun:
				o.Say(fmt.Sprintf("would remove review folder %s, %s", id, size))
				goes()
				return
			}
			o.Say(fmt.Sprintf("removing review folder %s, %s", id, size))
			beforeReviewRemoval(id)
			if _, isYoung, err = o.ended(r, id); isYoung {
				err = errors.New("it was just written to")
			}
			if err == nil {
				err = r.remove(reviews, id)
			}
			if err != nil {
				left(err)
				stayed = true
				return
			}
			o.Say(fmt.Sprintf("removed review folder %s, %s", id, size))
			goes()
		}()
	}
	if went > 0 {
		that := "went"
		if o.DryRun {
			that = "would go"
		}
		o.Say(fmt.Sprintf("%d of the review folders that %s are of no project", went, that))
	}
	if young > 0 {
		o.Say(fmt.Sprintf("%d review folder(s) are left: written in the last %d days (clean.reviews_days)", young, o.Days))
	}
	if nobodys > 0 {
		o.Say(fmt.Sprintf("%d review folder(s) are left: of no project qm can name", nobodys))
	}
	if unread > 0 {
		o.Say(fmt.Sprintf("%d review folder(s) are left: their job.json was not read, so whose they are is not known", unread))
	}
	return removed, stayed
}

// ended is what the folder of review r, named id, takes, when its job is that
// review's and of one of the projects (or All), and the review has ended and was last
// written more than Days days ago; young says it was written since.
func (o OldReviews) ended(r *reviewFolder, id string) (size Usage, young bool, err error) {
	var t tally
	if err := r.walk(".", false, &t); err != nil {
		return t.Usage, false, err
	}
	if !t.Written.Before(o.Now.AddDate(0, 0, -o.Days)) {
		return t.Usage, true, nil
	}
	if t.Partial {
		return t.Usage, false, errors.New("not all of it could be read")
	}
	switch job, err := r.job(); {
	case err != nil:
		return t.Usage, false, fmt.Errorf("its job file was not read: %w", err)
	case job.ID != id:
		return t.Usage, false, fmt.Errorf("its job file is of review %q", job.ID)
	case !o.All && !slices.Contains(o.Projects, job.UpProject):
		return t.Usage, false, fmt.Errorf("its job file names project %q", job.UpProject)
	}
	b, err := readHeld(r.pad, spawn.StatusFile)
	if err != nil {
		return t.Usage, false, fmt.Errorf("its status was not read: %w", err)
	}
	if status, ended := spawn.ReviewEnded(b); !ended {
		return t.Usage, false, fmt.Errorf("its status is %q, not done or failed", status)
	}
	return t.Usage, false, nil
}

// openReviews opens the reviews folder dir through the folder it is in: both
// this user's, dir no link and on the same device.
func openReviews(dir string) (*os.Root, error) {
	parent := realPath(filepath.Dir(dir))
	before, err := os.Lstat(parent)
	if err != nil {
		return nil, err
	}
	if err := ownFolder(before); err != nil {
		return nil, fmt.Errorf("%s %w", parent, err)
	}
	above, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer func() { _ = above.Close() }()
	if held, err := above.Stat("."); err != nil || !os.SameFile(before, held) {
		return nil, errors.Join(err, fmt.Errorf("%s was replaced while it was opened", parent))
	}
	return openOwn(above, before, filepath.Base(dir))
}

// openOwn opens the folder name of the opened folder above, which top
// describes: this user's, no link, on the same device.
func openOwn(above *os.Root, top fs.FileInfo, name string) (*os.Root, error) {
	seen, err := above.Lstat(name)
	if err != nil {
		return nil, err
	}
	if err := ownFolder(seen); err != nil {
		return nil, fmt.Errorf("%s %w", name, err)
	}
	if !sameDevice(seen, top) {
		return nil, fmt.Errorf("%s is on another device", name)
	}
	return openSame(above, name, name, seen)
}

// reviewFolder is one review's folder, held open: pad is the folder, and top
// the reviews folder's device, as scratchFolder's walk takes them.
type reviewFolder struct{ scratchFolder }

func openReview(reviews *os.Root, id string) (*reviewFolder, error) {
	top, err := reviews.Stat(".")
	if err != nil {
		return nil, err
	}
	held, err := openOwn(reviews, top, id)
	if err != nil {
		return nil, err
	}
	return &reviewFolder{scratchFolder{pad: held, top: top}}, nil
}

// heldJob is what the job file in a review's folder says of whose it is.
type heldJob struct {
	ID        string `json:"id"`
	UpProject string `json:"up_project"`
}

func (r *reviewFolder) job() (job heldJob, err error) {
	b, err := readHeld(r.pad, jobFile)
	if err != nil {
		return job, err
	}
	return job, json.Unmarshal(b, &job)
}

// remove removes the review's folder, named id in reviews: what it holds
// through the folder itself, and then the empty folder, each only when id still
// names it. Its status and its job file go last: a folder of which something
// stays is still known for an ended review.
func (r *reviewFolder) remove(reviews *os.Root, id string) error {
	if err := r.named(reviews, id); err != nil {
		return fmt.Errorf("%w: nothing in it is removed", err)
	}
	entries, err := r.entries()
	if err != nil {
		return err
	}
	var last []string
	for _, e := range entries {
		if name := e.Name(); name == spawn.StatusFile || name == jobFile {
			last = append(last, name)
		} else if rerr := r.pad.RemoveAll(name); err == nil {
			err = rerr
		}
	}
	for _, name := range last {
		if err == nil {
			err = r.pad.Remove(name)
		}
	}
	if err != nil {
		return fmt.Errorf("not all of it was removed: %w", err)
	}
	if err := r.named(reviews, id); err != nil {
		return fmt.Errorf("%w: what it held is removed, and what is there now is left", err)
	}
	return reviews.Remove(id)
}

// named is an error unless id in reviews is still the review's folder.
func (r *reviewFolder) named(reviews *os.Root, id string) error {
	held, err := r.pad.Stat(".")
	if err != nil {
		return err
	}
	if now, err := reviews.Lstat(id); err != nil || !os.SameFile(held, now) {
		return errors.New("it was replaced meanwhile")
	}
	return nil
}

// readHeld reads the file name of the opened folder dir: a regular file of at
// most maxJobFile bytes, not a link, and never waited for.
func readHeld(dir *os.Root, name string) ([]byte, error) {
	seen, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !seen.Mode().IsRegular() {
		return nil, errors.New("no regular file")
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if held, err := f.Stat(); err != nil || !os.SameFile(seen, held) {
		return nil, errors.Join(err, errors.New("it was replaced while it was opened"))
	}
	b, err := io.ReadAll(io.LimitReader(f, maxJobFile+1))
	if err == nil && len(b) > maxJobFile {
		err = errors.New("too large")
	}
	return b, err
}
