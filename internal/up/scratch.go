package up

// A finished worker's scratchpad is emptied with it: Claude Code keeps each
// session's scratchpad folder as long as its transcript, and workers leave
// clones and build output in theirs. Only what a folder of the shape Claude
// Code makes holds is removed, through an os.Root of that folder itself,
// which nothing done in it leaves. The folders stay: a session resumed later
// finds its own, and nothing is unlinked by a name that could have been
// swapped.
//
// What the walk of a folder finds can keep all of it: a git repository or
// worktree, whose work may be nowhere else, or a folder it could not read,
// which may hold one. So does the record of another session on the same
// folder (shared).

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// scratchTemps are the folders Claude Code may have put this user's
// claude-<uid> folder in: CLAUDE_CODE_TMPDIR, the system's temporary folder
// and /tmp, which it uses whatever TMPDIR says. Tests replace it, and
// scratchUID.
var scratchTemps = func() []string {
	var out []string
	if d := os.Getenv("CLAUDE_CODE_TMPDIR"); filepath.IsAbs(d) {
		out = append(out, filepath.Clean(d))
	}
	return slices.Compact(append(out, filepath.Clean(os.TempDir()), "/tmp"))
}

var scratchUID = os.Getuid

// beforeSessionOpen runs between the checks of a scratchpad's folders and the
// opens of its session folder and of it; tests use it.
var beforeSessionOpen = func() {}

// sessionFolder is a folder named after a session.
var sessionFolder = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Scratch empties the scratchpads of sessions qm has just marked done, and
// says each line about them. Recorded is the folder a session's hooks
// recorded, "" when none (hooks.RecordedScratch), and Sessions the ones that
// have a record (hooks.ScratchSessions). Live lists the Claude sessions
// running now. With Closed, a tab of the worker was just closed, and
// its claude gets usersWait to end. With DryRun nothing is removed. Keep,
// when set, says why everything is left.
type Scratch struct {
	Recorded func(sid string) (string, error)
	Sessions func() ([]string, error)
	Live     func() (map[string]bool, error)
	Sleep    func(time.Duration)
	Closed   bool
	DryRun   bool
	Keep     string
	Say      func(line string)
}

// Empty empties the recorded scratchpad of each of sessions, one worker's,
// while none of them runs. It says nothing when there is nothing recorded,
// no folder at a recorded path of the right shape, or nothing in it.
func (s Scratch) Empty(sessions []string) {
	wait := s.Closed
	for _, sid := range sessions {
		dir, err := s.Recorded(sid)
		if err != nil {
			s.Say(fmt.Sprintf("its scratchpad is left: the record of session %s could not be read: %v", sid, err))
			continue
		}
		if dir == "" {
			continue
		}
		left := func(why any) { s.Say(fmt.Sprintf("its scratchpad %s is left: %v", dir, why)) }
		at, err := scratchShape(dir, sid)
		if err != nil {
			left(err)
			continue
		}
		if gone(dir) {
			continue
		}
		if s.Keep != "" {
			left(s.Keep)
			continue
		}
		f, err := openScratch(at)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				left(err)
			}
			continue
		}
		if entries, err := f.entries(); err == nil && len(entries) == 0 {
			f.close()
			continue
		}
		var size tally
		err = f.walk(".", false, &size)
		// A repository found is the reason said, whatever else keeps the folder:
		// it keeps it after that has passed.
		switch about := size.String(); {
		case s.DryRun && f.repo != "":
			// Not "is left": qm finish removes its worktree before this, and
			// that may be the one in here.
			s.Say(fmt.Sprintf("its scratchpad %s is kept while %s", dir, f.repo))
		case f.repo != "":
			left(f.repo)
		case err != nil:
			left(err)
		case s.DryRun:
			if why := s.holds(f, sessions); why != "" {
				left(why)
				break
			}
			s.Say(fmt.Sprintf("its scratchpad %s, %s, would be emptied if its tab is closed or gone and it does not run", dir, about))
		default:
			// Asked before anything is changed, and again right before the
			// removal. A session that resumes after that is not seen.
			why := s.running(sessions, wait)
			wait = false
			if why == "" {
				why = s.holds(f, sessions)
			}
			if why != "" {
				left(why)
				break
			}
			s.Say(fmt.Sprintf("emptying its scratchpad %s, %s", dir, about))
			if err := f.repair(); err != nil {
				left(cmp.Or(f.repo, err.Error()))
				break
			}
			// Again, with what the repair's walk found.
			if why := s.holds(f, sessions); why != "" {
				left(why)
				break
			}
			// What goes is listed now: nothing is read between the running
			// sessions, asked last, and the removal.
			entries, err := f.entries()
			if err != nil {
				left("it could not be listed: " + err.Error())
				break
			}
			if why := s.running(sessions, false); why != "" {
				left(why)
				break
			}
			if err := f.empty(entries); err != nil {
				left(err)
				break
			}
			s.Say(fmt.Sprintf("emptied its scratchpad %s, %s", dir, about))
		}
		f.close()
	}
}

func gone(dir string) bool {
	_, err := os.Lstat(dir)
	return errors.Is(err, fs.ErrNotExist)
}

// running says why the scratchpads stay: one of sessions runs, or that
// cannot be told. "" when none runs. With wait it gives them usersWait to
// end.
func (s Scratch) running(sessions []string, wait bool) string {
	for left := usersWait; ; left -= usersCheck {
		live, err := s.Live()
		if err != nil {
			return "the running sessions were not read: " + err.Error()
		}
		if !slices.ContainsFunc(sessions, func(sid string) bool { return live[sid] }) {
			return ""
		}
		if !wait || left <= 0 {
			return "the worker still runs"
		}
		s.Sleep(usersCheck)
	}
}

// holds says why the scratchpad f stays whether or not one of sessions runs:
// what its walks found in it, or another session's record. "" when nothing
// keeps it.
func (s Scratch) holds(f *scratchFolder, sessions []string) string {
	if why := cmp.Or(f.repo, f.unreadable); why != "" {
		return why
	}
	pad, err := f.pad.Stat(".")
	if err != nil {
		return "it could not be looked at: " + err.Error()
	}
	return s.shared(pad, sessions)
}

// shared says why the scratchpad pad stays for a session that is not among
// sessions and records the same folder, by whatever path, or that this cannot
// be told. "" when none does. The reason names no session.
func (s Scratch) shared(pad fs.FileInfo, sessions []string) string {
	all, err := s.Sessions()
	if err != nil {
		return "the scratchpad records could not be read: " + err.Error()
	}
	for _, sid := range all {
		if slices.Contains(sessions, sid) {
			continue
		}
		dir, err := s.Recorded(sid)
		if err != nil {
			return "another session's scratchpad record could not be read"
		}
		if dir == "" {
			continue
		}
		switch info, err := os.Stat(dir); {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		case err != nil:
			return "another session's recorded folder could not be looked at"
		case os.SameFile(pad, info):
			return "another session has it recorded too"
		}
	}
	return ""
}

// scratchFolder is a scratchpad that may be emptied: pad is the folder
// itself, opened through the session folder, which was opened through the
// claude-<uid> folder root, whose device is top's. Holding it keeps a folder
// put in its place later out of reach.
type scratchFolder struct {
	root, session, pad *os.Root
	top                fs.FileInfo
	// repo and unreadable are what the walks found that keeps the folder, the
	// first of each; "" when none. A repository is the reason said.
	repo, unreadable string
}

// scratchName is the scratchpad's name in its session folder.
const scratchName = "scratchpad"

func (f *scratchFolder) close() {
	for _, r := range []*os.Root{f.pad, f.session, f.root} {
		if r != nil {
			_ = r.Close()
		}
	}
}

// scratchPlace is a recorded path of the right shape: the claude-<uid> folder
// base and, below it, the session folder dir.
type scratchPlace struct {
	base, first, dir string
}

// scratchShape says whether the recorded path dir has the shape of a
// scratchpad, whatever is there: <tmp>/claude-<uid>/<a>/<b>/scratchpad, where
// <tmp> is one of scratchTemps and <b>, when it is a session's id, is sid.
func scratchShape(dir, sid string) (scratchPlace, error) {
	var at scratchPlace
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return at, errors.New("the path is not absolute and clean")
	}
	if filepath.Base(dir) != scratchName {
		return at, errors.New("its last element is not scratchpad")
	}
	second := filepath.Dir(dir)
	first := filepath.Dir(second)
	top := filepath.Dir(first)
	claude := "claude-" + strconv.Itoa(scratchUID())
	tmp, ok := scratchTemp(filepath.Dir(top))
	if filepath.Base(top) != claude || !ok {
		return at, fmt.Errorf("it is not two folders below Claude Code's temporary folder (%s)", claude)
	}
	if b := filepath.Base(second); sessionFolder.MatchString(b) && b != sid {
		return at, fmt.Errorf("its folder is session %s's", b)
	}
	at.base = filepath.Join(tmp, claude)
	at.first = filepath.Base(first)
	at.dir = path.Join(at.first, filepath.Base(second))
	return at, nil
}

// openScratch is the only way a folder comes to be emptied. claude-<uid> must
// be this user's folder, closed to others, and <a>, <b> and scratchpad must be
// folders of this user, none a link. A folder that is gone is fs.ErrNotExist.
// The caller closes what is returned.
func openScratch(at scratchPlace) (*scratchFolder, error) {
	before, err := os.Lstat(at.base)
	if err != nil {
		return nil, err
	}
	if err := ownFolder(before); err != nil {
		return nil, fmt.Errorf("%s %w", at.base, err)
	}
	root, err := os.OpenRoot(at.base)
	if err != nil {
		return nil, err
	}
	f := &scratchFolder{root: root}
	if err := f.check(at, before); err != nil {
		f.close()
		return nil, err
	}
	return f, nil
}

// check is openScratch's look at the opened claude-<uid> folder, which before
// describes, at the folders below it, and its opens of the session folder and
// of the scratchpad in it.
func (f *scratchFolder) check(at scratchPlace, before fs.FileInfo) (err error) {
	if f.top, err = f.root.Stat("."); err != nil {
		return err
	}
	switch {
	case !os.SameFile(before, f.top):
		return fmt.Errorf("%s was replaced while it was opened", at.base)
	case f.top.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("%s is open to other users", at.base)
	}
	seen := map[string]fs.FileInfo{}
	pad := path.Join(at.dir, scratchName)
	for _, name := range []string{at.first, at.dir, pad} {
		info, err := f.root.Lstat(name)
		if err != nil {
			return err
		}
		if err := ownFolder(info); err != nil {
			return fmt.Errorf("%s %w", name, err)
		}
		seen[name] = info
	}
	beforeSessionOpen()
	if f.session, err = openSame(f.root, at.dir, at.dir, seen[at.dir]); err != nil {
		return err
	}
	f.pad, err = openSame(f.session, scratchName, pad, seen[pad])
	return err
}

// openSame opens the folder name below root, which must be the one seen
// describes; shown names it in the reason when it is not.
func openSame(root *os.Root, name, shown string, seen fs.FileInfo) (*os.Root, error) {
	r, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	held, err := r.Stat(".")
	if err == nil && !os.SameFile(seen, held) {
		err = fmt.Errorf("%s was replaced while it was opened", shown)
	}
	if err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

// scratchTemp resolves dir, and says whether it is one of scratchTemps.
func scratchTemp(dir string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	return resolved, slices.ContainsFunc(scratchTemps(), func(t string) bool {
		r, err := filepath.EvalSymlinks(t)
		return err == nil && r == resolved
	})
}

// ownFolder says why info is not that of a real folder of this user.
func ownFolder(info fs.FileInfo) error {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return errors.New("is a link")
	case !info.IsDir():
		return errors.New("is not a folder")
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != scratchUID() {
		return errors.New("is not this user's: another user owns it")
	}
	return nil
}

func sameDevice(a, b fs.FileInfo) bool {
	x, okx := a.Sys().(*syscall.Stat_t)
	y, oky := b.Sys().(*syscall.Stat_t)
	return okx && oky && x.Dev == y.Dev
}

// entries lists what the scratchpad or its folder name holds; what was read
// comes back with an error too.
func (f *scratchFolder) entries(name ...string) ([]fs.DirEntry, error) {
	dir, err := f.pad.Open(path.Join(".", path.Join(name...)))
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	return dir.ReadDir(-1)
}

// holdsRepo records the first repository found.
func (f *scratchFolder) holdsRepo(why string) {
	f.repo = cmp.Or(f.repo, why)
}

// unread records the first thing that could not be read, at name: a repository
// may be there.
func (f *scratchFolder) unread(name string) {
	if name == "." {
		name = "it"
	}
	f.unreadable = cmp.Or(f.unreadable, name+" could not be read, so it may hold a repository")
}

// walk adds what name, in the scratchpad ("." is itself), and what is below
// take on disk to t, links not followed; t is Partial when something could not
// be read. A folder on another device (a mount) is an error. With repair each
// folder gets the permissions its removal needs: a Go module cache has
// folders with none to write. A repository or worktree it comes by
// (holdsRepo), and what it could not read (unread), it records.
func (f *scratchFolder) walk(name string, repair bool, t *tally) error {
	info, err := f.pad.Lstat(name)
	if err != nil {
		t.Partial = true
		f.unread(name)
		return nil
	}
	// In any case: a case-insensitive disk finds .GIT as .git.
	if strings.EqualFold(path.Base(name), ".git") {
		f.holdsRepo("it holds a git repository or worktree: " + name)
	}
	if info.IsDir() && !sameDevice(info, f.top) {
		if name == "." {
			return errors.New("it is on another device")
		}
		return fmt.Errorf("%s inside it is on another device", name)
	}
	t.add(info)
	if !info.IsDir() {
		return nil
	}
	if perm := info.Mode().Perm(); repair && perm&0o700 != 0o700 {
		_ = f.pad.Chmod(name, perm|0o700) // the removal says what stays
	}
	entries, err := f.entries(name)
	if err != nil {
		t.Partial = true
		f.unread(name)
	}
	switch {
	case !bareRepository(entries):
	case name == ".":
		f.holdsRepo("it is a git repository itself")
	default:
		f.holdsRepo("it holds a git repository: " + name)
	}
	for _, e := range entries {
		if err := f.walk(path.Join(name, e.Name()), repair, t); err != nil {
			return err
		}
	}
	return nil
}

// bareRepository says a folder with these entries is one: it has no .git to
// be known by. Their case does not count, as for .git.
func bareRepository(entries []fs.DirEntry) bool {
	for _, want := range []string{"HEAD", "objects", "refs"} {
		if !slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return strings.EqualFold(e.Name(), want) }) {
			return false
		}
	}
	return true
}

// repair gives each folder of the scratchpad the permissions its removal
// needs. The walk also looks again, right before the removal, for a mount and
// for a repository.
func (f *scratchFolder) repair() error {
	return f.walk(".", true, &tally{})
}

// empty removes entries, the scratchpad's as they were listed, one by one; the
// folder stays. What cannot go does not keep the rest, and the first such is
// the error.
func (f *scratchFolder) empty(entries []fs.DirEntry) (err error) {
	for _, e := range entries {
		if rerr := f.pad.RemoveAll(e.Name()); err == nil {
			err = rerr
		}
	}
	if err != nil {
		return fmt.Errorf("not all of it was removed: %w", err)
	}
	return nil
}

// sizeAbout is n bytes in the decimal units macOS shows: "about 1.2 GB",
// rounded to the nearest, or "at least 1.2 GB", rounded down, when not all
// could be counted.
func sizeAbout(n int64, complete bool) string {
	about := "about "
	if !complete {
		about = "at least "
	}
	if n < 1000 {
		return fmt.Sprintf("%s%d B", about, n)
	}
	for tenth, unit := int64(100), 0; ; tenth, unit = tenth*1000, unit+1 {
		tenths := n / tenth
		if complete && n%tenth >= tenth/2 {
			tenths++
		}
		if tenths < 10000 || unit == 3 {
			return fmt.Sprintf("%s%d.%d %s", about, tenths/10, tenths%10, []string{"KB", "MB", "GB", "TB"}[unit])
		}
	}
}
