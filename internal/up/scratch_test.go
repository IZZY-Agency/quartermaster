package up

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// scratchWorld is a temporary folder of the test's own in the place of the
// one Claude Code uses, and the folders recorded for its sessions.
type scratchWorld struct {
	t         *testing.T
	tmp, root string // root is <tmp>/claude-<uid>
	recorded  map[string]string
}

func newScratchWorld(t *testing.T) scratchWorld {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := scratchTemps
	scratchTemps = func() []string { return []string{tmp} }
	t.Cleanup(func() { scratchTemps = old })
	w := scratchWorld{t: t, tmp: tmp, root: filepath.Join(tmp, "claude-"+strconv.Itoa(os.Getuid())), recorded: map[string]string{}}
	w.mkdir(w.root)
	return w
}

func (w scratchWorld) mkdir(dir string) {
	w.t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
}

// pad makes the scratchpad <root>/s/<n>/scratchpad holding one file of size
// bytes.
func (w scratchWorld) pad(n string, size int) string {
	w.t.Helper()
	dir := filepath.Join(w.root, "s", n, "scratchpad")
	w.write(filepath.Join(dir, "out", "build.bin"), size)
	return dir
}

func (w scratchWorld) write(path string, size int) {
	w.t.Helper()
	w.mkdir(filepath.Dir(path))
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w scratchWorld) link(target, link string) {
	w.t.Helper()
	w.mkdir(filepath.Dir(link))
	if err := os.Symlink(target, link); err != nil {
		w.t.Fatal(err)
	}
}

func (w scratchWorld) chmod(dir string, mode fs.FileMode) {
	w.t.Helper()
	if err := os.Chmod(dir, mode); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

func (w scratchWorld) record(sid, dir string) { w.recorded[sid] = dir }

func nothingRuns() (map[string]bool, error) { return map[string]bool{}, nil }

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// remove runs s on the sessions and returns what it said.
func (w scratchWorld) remove(s Scratch, sessions ...string) string {
	var lines []string
	if s.Recorded == nil {
		s.Recorded = func(sid string) (string, error) { return w.recorded[sid], nil }
	}
	if s.Live == nil {
		s.Live = nothingRuns
	}
	if s.Sessions == nil {
		s.Sessions = func() ([]string, error) { return slices.Sorted(maps.Keys(w.recorded)), nil }
	}
	if s.Sleep == nil {
		s.Sleep = func(time.Duration) {}
	}
	if s.Say == nil {
		s.Say = func(line string) { lines = append(lines, line) }
	}
	s.Empty(sessions)
	return strings.Join(lines, "\n")
}

// onDisk is the size qm says of dir.
func onDisk(dir string) string { return measure(dir, nil).String() }

func emptiedLines(path, size string) string {
	return "emptying its scratchpad " + path + ", " + size + "\nemptied its scratchpad " + path + ", " + size
}

// full says pad's scratchpad still holds its file.
func full(t *testing.T, pad string) bool {
	t.Helper()
	return exists(t, filepath.Join(pad, "out", "build.bin"))
}

// emptied says dir is still a folder and holds nothing.
func emptied(t *testing.T, dir string) bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) == 0
}

func TestScratchEmptiesTheFolderOfEachSessionAndSaysSo(t *testing.T) {
	w := newScratchWorld(t)
	a, b := w.pad("one", 1000), w.pad("two", 1_500_000)
	w.record("s1", a)
	w.record("s2", b)
	want := emptiedLines(a, onDisk(a)) + "\n" + emptiedLines(b, onDisk(b))
	if got := w.remove(Scratch{}, "s1", "s2", "never-recorded"); got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	// The folders stay: a session resumed later finds its own.
	for _, p := range []string{a, b} {
		if !emptied(t, p) {
			t.Errorf("%s is not an empty folder", p)
		}
	}
	// An empty one is nothing to speak of, in a dry run too.
	for _, s := range []Scratch{{}, {DryRun: true}} {
		if got := w.remove(s, "s1", "s2"); got != "" {
			t.Errorf("lines = %q, want none", got)
		}
	}
}

// Each folder is said before anything of it is touched, and after.
func TestScratchAnnouncesBeforeItEmpties(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	var there []bool
	w.remove(Scratch{Say: func(string) { there = append(there, exists(t, filepath.Join(a, "out", "build.bin"))) }}, "s1")
	if !slices.Equal(there, []bool{true, false}) {
		t.Errorf("the file was there when each line was said: %v", there)
	}
}

func TestScratchLeavesWhatIsBesideTheScratchpad(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 2048)
	other := filepath.Join(filepath.Dir(a), "tasks", "t.output")
	w.write(other, 1)
	w.record("s1", a)
	size := onDisk(a)
	if got, want := w.remove(Scratch{}, "s1"), emptiedLines(a, size); got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	if !emptied(t, a) || !exists(t, other) {
		t.Errorf("the scratchpad or what is beside it: %v, %v", emptied(t, a), exists(t, other))
	}
}

func TestScratchSaysNothingWithNothingToRemove(t *testing.T) {
	w := newScratchWorld(t)
	w.record("s1", filepath.Join(w.root, "s", "gone", "scratchpad"))
	for _, keep := range []string{"", "its tab was left open"} {
		if got := w.remove(Scratch{Keep: keep}, "s1", "s2", ""); got != "" {
			t.Errorf("lines = %q, want none", got)
		}
	}
}

func TestScratchSaysARecordItCouldNotRead(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	size := onDisk(a)
	recorded := func(sid string) (string, error) {
		if sid == "bad" {
			return "", errors.New("it is a link")
		}
		return a, nil
	}
	want := "its scratchpad is left: the record of session bad could not be read: it is a link\n" + emptiedLines(a, size)
	if got := w.remove(Scratch{Recorded: recorded}, "bad", "s1"); got != want {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

func TestScratchKeepsTheFoldersItIsToldTo(t *testing.T) {
	w := newScratchWorld(t)
	a, b := w.pad("one", 10), w.pad("two", 10)
	w.record("s1", a)
	w.record("s2", b)
	got := w.remove(Scratch{Keep: "its tab was left open"}, "s1", "s2")
	want := "its scratchpad " + a + " is left: its tab was left open\nits scratchpad " + b + " is left: its tab was left open"
	if got != want || !full(t, a) || !full(t, b) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

func TestScratchKeepsTheFoldersOfARunningWorker(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	for name, tc := range map[string]struct {
		live func() (map[string]bool, error)
		why  string
	}{
		"its session runs": {func() (map[string]bool, error) { return map[string]bool{"s1": true}, nil }, "the worker still runs"},
		// s2 has no folder of its own: it is the worker all the same.
		"another of the marked sessions runs": {func() (map[string]bool, error) { return map[string]bool{"s2": true}, nil }, "the worker still runs"},
		"the processes cannot be listed":      {func() (map[string]bool, error) { return nil, errors.New("no list") }, "the running sessions were not read: no list"},
	} {
		got := w.remove(Scratch{Live: tc.live}, "s1", "s2")
		if want := "its scratchpad " + a + " is left: " + tc.why; got != want {
			t.Errorf("%s: lines = %q, want %q", name, got, want)
		}
		if !full(t, a) {
			t.Fatalf("%s: the folder was emptied", name)
		}
	}
}

// A session resumed while an earlier folder goes keeps what is left.
func TestScratchAsksAgainBeforeEachFolder(t *testing.T) {
	w := newScratchWorld(t)
	a, b := w.pad("one", 10), w.pad("two", 10)
	w.record("s1", a)
	size := onDisk(a)
	w.record("s2", b)
	polls := 0
	got := w.remove(Scratch{Live: func() (map[string]bool, error) {
		polls++
		return map[string]bool{"s2": polls > 2}, nil // two looks at each folder
	}}, "s1", "s2")
	if want := emptiedLines(a, size) + "\nits scratchpad " + b + " is left: the worker still runs"; got != want {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if !full(t, b) {
		t.Error("the second folder was emptied")
	}
}

// A closed tab's claude takes a moment to end.
func TestScratchWaitsForTheClosedWorkerToEnd(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	size := onDisk(a)
	polls := 0
	s := Scratch{Closed: true, Live: func() (map[string]bool, error) {
		polls++
		return map[string]bool{"s1": polls < 3}, nil
	}}
	if got := w.remove(s, "s1"); got != emptiedLines(a, size) {
		t.Fatalf("lines = %q after %d polls", got, polls)
	}
}

func TestScratchDryRunRemovesNothing(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.chmod(filepath.Join(a, "out"), 0o500)
	w.record("s1", a)
	size := onDisk(a)
	// The worker may still run: a finish would close its tab first.
	s := Scratch{DryRun: true, Live: func() (map[string]bool, error) { return map[string]bool{"s1": true}, nil }}
	if got, want := w.remove(s, "s1"), "its scratchpad "+a+", "+size+", would be emptied if its tab is closed or gone and it does not run"; got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	info, err := os.Stat(filepath.Join(a, "out"))
	if err != nil || info.Mode().Perm() != 0o500 || !exists(t, filepath.Join(a, "out", "build.bin")) {
		t.Errorf("a dry run changed the folder: %v, %v", info, err)
	}
}

const otherSession = "99999999-8888-4777-8666-555555555555"

// Only <root>/claude-<uid>/<a>/<b>/scratchpad, with no link below the root,
// is removed.
func TestScratchRefusals(t *testing.T) {
	uid := strconv.Itoa(os.Getuid())
	shape := "it is not two folders below Claude Code's temporary folder (claude-" + uid + ")"
	// Each case returns the recorded path, what must survive and the reason.
	for name, tc := range map[string]func(w scratchWorld) (path, kept, why string){
		"outside the temporary folder": func(w scratchWorld) (string, string, string) {
			dir := filepath.Join(w.tmp, "elsewhere", "a", "b", "scratchpad")
			w.write(filepath.Join(dir, "keep"), 1)
			return dir, filepath.Join(dir, "keep"), shape
		},
		"another user's claude folder": func(w scratchWorld) (string, string, string) {
			dir := filepath.Join(w.tmp, "claude-0"+uid, "s", "x", "scratchpad")
			w.write(filepath.Join(dir, "keep"), 1)
			return dir, filepath.Join(dir, "keep"), shape
		},
		"one folder deeper": func(w scratchWorld) (string, string, string) {
			dir := filepath.Join(w.root, "s", "x", "repo", "scratchpad")
			w.write(filepath.Join(dir, "keep"), 1)
			return dir, filepath.Join(dir, "keep"), shape
		},
		"one folder short": func(w scratchWorld) (string, string, string) {
			dir := filepath.Join(w.root, "s", "scratchpad")
			w.write(filepath.Join(dir, "keep"), 1)
			return dir, filepath.Join(dir, "keep"), shape
		},
		"a sibling of the claude folder": func(w scratchWorld) (string, string, string) {
			dir := filepath.Join(w.root+"-old", "s", "x", "scratchpad")
			w.write(filepath.Join(dir, "keep"), 1)
			return dir, filepath.Join(dir, "keep"), shape
		},
		"a sibling of the temporary folder": func(w scratchWorld) (string, string, string) {
			sibling := w.tmp + "-old"
			w.t.Cleanup(func() { _ = os.RemoveAll(sibling) })
			dir := filepath.Join(sibling, "claude-"+uid, "s", "x", "scratchpad")
			w.write(filepath.Join(dir, "keep"), 1)
			return dir, filepath.Join(dir, "keep"), shape
		},
		"another session's folder": func(w scratchWorld) (string, string, string) {
			dir := filepath.Join(w.root, "-project", otherSession, "scratchpad")
			w.write(filepath.Join(dir, "keep"), 1)
			return dir, filepath.Join(dir, "keep"), "its folder is session " + otherSession + "'s"
		},
		"the scratchpad is a link": func(w scratchWorld) (string, string, string) {
			target := w.pad("target", 1)
			dir := filepath.Join(w.root, "s", "x", "scratchpad")
			w.link(target, dir)
			return dir, filepath.Join(target, "out", "build.bin"), "scratchpad is a link"
		},
		"the folder above it is a link that stays inside": func(w scratchWorld) (string, string, string) {
			target := w.pad("target", 1)
			w.link("target", filepath.Join(w.root, "s", "x"))
			return filepath.Join(w.root, "s", "x", "scratchpad"), filepath.Join(target, "out", "build.bin"), "x is a link"
		},
		"the folder above it is a link that leads out": func(w scratchWorld) (string, string, string) {
			out := filepath.Join(w.tmp, "out")
			w.write(filepath.Join(out, "scratchpad", "keep"), 1)
			w.link(out, filepath.Join(w.root, "s", "x"))
			return filepath.Join(w.root, "s", "x", "scratchpad"), filepath.Join(out, "scratchpad", "keep"), "x is a link"
		},
		"the first folder is a link that stays inside": func(w scratchWorld) (string, string, string) {
			target := w.pad("x", 1)
			w.link("s", filepath.Join(w.root, "t"))
			return filepath.Join(w.root, "t", "x", "scratchpad"), filepath.Join(target, "out", "build.bin"), "t is a link"
		},
		"the first folder is a link that leads out": func(w scratchWorld) (string, string, string) {
			out := filepath.Join(w.tmp, "out")
			w.write(filepath.Join(out, "x", "scratchpad", "keep"), 1)
			w.link(out, filepath.Join(w.root, "t"))
			return filepath.Join(w.root, "t", "x", "scratchpad"), filepath.Join(out, "x", "scratchpad", "keep"), "t is a link"
		},
		"the claude folder is a link": func(w scratchWorld) (string, string, string) {
			real := filepath.Join(w.tmp, "moved")
			w.write(filepath.Join(real, "s", "x", "scratchpad", "keep"), 1)
			if err := os.Remove(w.root); err != nil {
				w.t.Fatal(err)
			}
			w.link(real, w.root)
			return filepath.Join(w.root, "s", "x", "scratchpad"), filepath.Join(real, "s", "x", "scratchpad", "keep"), "claude-" + uid + " is a link"
		},
		"the claude folder is open to others": func(w scratchWorld) (string, string, string) {
			dir := w.pad("x", 1)
			w.chmod(w.root, 0o750)
			return dir, filepath.Join(dir, "out", "build.bin"), "claude-" + uid + " is open to other users"
		},
		"a last element that is not scratchpad": func(w scratchWorld) (string, string, string) {
			dir := filepath.Join(w.root, "s", "x", "other")
			w.write(filepath.Join(dir, "keep"), 1)
			return dir, filepath.Join(dir, "keep"), "its last element is not scratchpad"
		},
		"a path that is not clean": func(w scratchWorld) (string, string, string) {
			a := w.pad("x", 1)
			return filepath.Dir(a) + "/../x/scratchpad", filepath.Join(a, "out", "build.bin"), "the path is not absolute and clean"
		},
		"a relative path": func(w scratchWorld) (string, string, string) {
			a := w.pad("x", 1)
			return "scratchpad", filepath.Join(a, "out", "build.bin"), "the path is not absolute and clean"
		},
		"a file": func(w scratchWorld) (string, string, string) {
			file := filepath.Join(w.root, "s", "x", "scratchpad")
			w.write(file, 1)
			return file, file, "scratchpad is not a folder"
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newScratchWorld(t)
			path, kept, why := tc(w)
			w.record("s1", path)
			got := w.remove(Scratch{}, "s1")
			if !strings.HasPrefix(got, "its scratchpad "+path+" is left: ") || !strings.HasSuffix(got, why) {
				t.Errorf("lines = %q, want it left: %s", got, why)
			}
			if !exists(t, kept) {
				t.Error("it was removed")
			}
		})
	}
}

// Both layouts Claude Code uses have the shape, and the temporary folder may
// be named through a link, as /tmp is on macOS.
func TestScratchAcceptsItsOwnLayouts(t *testing.T) {
	w := newScratchWorld(t)
	alias := filepath.Join(t.TempDir(), "alias")
	w.link(w.tmp, alias)
	scratchTemps = func() []string { return []string{alias} }
	own := filepath.Join(w.root, "-project", otherSession, "scratchpad")
	w.write(filepath.Join(own, "keep"), 1)
	linked := w.pad("7", 1)
	w.record(otherSession, own)
	w.record("s2", filepath.Join(alias, filepath.Base(w.root), "s", "7", "scratchpad"))
	w.remove(Scratch{}, otherSession, "s2")
	if !emptied(t, own) || !emptied(t, linked) {
		t.Errorf("emptied: %v, %v", emptied(t, own), emptied(t, linked))
	}
}

// A test cannot give a folder away, so it changes who it takes itself for.
func TestScratchRefusesAnotherOwner(t *testing.T) {
	w := newScratchWorld(t)
	old := scratchUID
	scratchUID = func() int { return os.Getuid() + 1 }
	t.Cleanup(func() { scratchUID = old })
	dir := filepath.Join(w.tmp, "claude-"+strconv.Itoa(os.Getuid()+1), "s", "x", "scratchpad")
	w.write(filepath.Join(dir, "keep"), 1)
	w.record("s1", dir)
	if got := w.remove(Scratch{}, "s1"); !strings.HasSuffix(got, "is not this user's: another user owns it") {
		t.Errorf("lines = %q", got)
	}
	if !exists(t, filepath.Join(dir, "keep")) {
		t.Fatal("it was removed")
	}
}

func TestScratchRemovesLinksInsideAsLinks(t *testing.T) {
	w := newScratchWorld(t)
	outside := filepath.Join(w.tmp, "outside", "precious")
	w.write(outside, 5_000_000)
	beside := w.pad("two", 5)
	a := w.pad("one", 100)
	w.link(filepath.Dir(outside), filepath.Join(a, "dir-link"))
	w.link(outside, filepath.Join(a, "file-link"))
	w.link(filepath.Join("..", "..", "two"), filepath.Join(a, "inside-the-root"))
	w.record("s1", a)
	size := onDisk(a)
	// The size is of the folder's own files, not of the link targets.
	if got, want := w.remove(Scratch{}, "s1"), emptiedLines(a, size); got != want {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if !emptied(t, a) || !exists(t, outside) || !full(t, beside) {
		t.Errorf("emptied: %v, targets kept: %v, %v", emptied(t, a), exists(t, outside), full(t, beside))
	}
}

// A Go module cache in a scratchpad has folders with no write permission.
func TestScratchRemovesReadOnlyFolders(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 100)
	ro := filepath.Join(a, "mod")
	w.write(filepath.Join(ro, "sub", "f.go"), 1)
	w.chmod(filepath.Join(ro, "sub"), 0o500)
	w.chmod(ro, 0o500)
	w.chmod(a, 0o500) // the scratchpad itself too
	w.record("s1", a)
	size := onDisk(a)
	if got, want := w.remove(Scratch{}, "s1"), emptiedLines(a, size); got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	if !emptied(t, a) {
		t.Error("the scratchpad is not an empty folder")
	}
}

// A folder that cannot be read may hold a repository: all is kept.
func TestScratchKeepsAScratchpadItCouldNotAllRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	w := newScratchWorld(t)
	a := w.pad("one", 100)
	w.write(filepath.Join(a, "closed", "f"), 1)
	w.chmod(filepath.Join(a, "closed"), 0)
	w.record("s1", a)
	want := "its scratchpad " + a + " is left: closed could not be read, so it may hold a repository"
	for _, dry := range []bool{false, true} {
		if got := w.remove(Scratch{DryRun: dry}, "s1"); got != want {
			t.Errorf("dry %v: lines = %q, want %q", dry, got, want)
		}
	}
	if !full(t, a) {
		t.Error("it was emptied")
	}
}

func TestScratchSaysWhatItCouldNotRemove(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root removes everything")
	}
	w := newScratchWorld(t)
	a := w.pad("one", 100)
	w.record("s1", a)
	size := onDisk(a)
	// Made read-only again after the repair, so what it holds cannot go.
	asked := 0
	got := w.remove(Scratch{Live: func() (map[string]bool, error) {
		if asked++; asked > 1 {
			w.chmod(filepath.Join(a, "out"), 0o500)
		}
		return nil, nil
	}}, "s1")
	want := "emptying its scratchpad " + a + ", " + size + "\nits scratchpad " + a + " is left: not all of it was removed: "
	if !strings.HasPrefix(got, want) || !full(t, a) {
		t.Fatalf("lines = %q, want %q...", got, want)
	}
}

// A volume mounted inside is not the worker's to remove. macOS lets a user
// attach a disk image; elsewhere a test cannot mount.
func TestScratchLeavesAScratchpadWithAMountInside(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("no mount without privileges here")
	}
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	mnt := filepath.Join(a, "out", "vol")
	w.mkdir(mnt)
	image := filepath.Join(w.tmp, "vol.dmg")
	if out, err := exec.Command("hdiutil", "create", "-size", "2m", "-fs", "HFS+", "-volname", "qmtest", image).CombinedOutput(); err != nil {
		t.Skipf("no disk image: %v: %s", err, out)
	}
	if out, err := exec.Command("hdiutil", "attach", "-nobrowse", "-mountpoint", mnt, image).CombinedOutput(); err != nil {
		t.Skipf("not attached: %v: %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("hdiutil", "detach", "-force", mnt).CombinedOutput(); err != nil {
			t.Errorf("detach: %v: %s", err, out)
		}
	})
	w.write(filepath.Join(mnt, "precious"), 1)
	w.record("s1", a)
	got := w.remove(Scratch{}, "s1")
	if want := "its scratchpad " + a + " is left: out/vol inside it is on another device"; got != want {
		t.Errorf("lines = %q, want %q", got, want)
	}
	for _, p := range []string{filepath.Join(mnt, "precious"), filepath.Join(a, "out", "build.bin")} {
		if !exists(t, p) {
			t.Errorf("%s was removed", p)
		}
	}
}

// The roots: CLAUDE_CODE_TMPDIR, the system's temporary folder and /tmp,
// where Claude Code puts its folder whatever TMPDIR says.
func TestScratchTemps(t *testing.T) {
	t.Setenv("CLAUDE_CODE_TMPDIR", "/somewhere/else")
	t.Setenv("TMPDIR", "/another/place")
	want := []string{"/somewhere/else", "/another/place", "/tmp"}
	if got := scratchTemps(); !slices.Equal(got, want) {
		t.Errorf("scratchTemps() = %q, want %q", got, want)
	}
}

// A session folder swapped for a link to another session's, before qm holds
// it or after, never leads the removal there.
func TestScratchStaysInTheSessionFolderItChecked(t *testing.T) {
	for _, when := range []string{"before it is held", "after the checks"} {
		t.Run(when, func(t *testing.T) {
			w := newScratchWorld(t)
			own, other := w.pad("one", 10), w.pad("two", 20)
			w.chmod(filepath.Join(other, "out"), 0o500)
			w.record("s1", own)
			session := filepath.Dir(own)
			moved := session + ".moved"
			done := false
			swap := func() {
				if done {
					return
				}
				done = true
				if err := os.Rename(session, moved); err != nil {
					t.Fatal(err)
				}
				w.link("two", session)
			}
			s := Scratch{}
			if when == "before it is held" {
				beforeSessionOpen = swap
				t.Cleanup(func() { beforeSessionOpen = func() {} })
			} else {
				s.Live = func() (map[string]bool, error) { swap(); return nil, nil }
			}
			got := w.remove(s, "s1")
			if !done {
				t.Fatal("nothing was swapped")
			}
			info, err := os.Stat(filepath.Join(other, "out"))
			if err != nil || info.Mode().Perm() != 0o500 || !exists(t, filepath.Join(other, "out", "build.bin")) {
				t.Errorf("the other session's folder changed: %v, %v; lines = %q", info, err, got)
			}
			// Held before the swap, the folder qm checked still goes, where it
			// is now; swapped before that, nothing goes.
			kept := full(t, filepath.Join(moved, "scratchpad"))
			if kept != (when == "before it is held") {
				t.Errorf("the checked folder left: %v; lines = %q", kept, got)
			}
		})
	}
}

// The running sessions are asked once more when the permissions are repaired,
// right before the removal.
func TestScratchAsksAgainAfterThePermissionRepair(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	out := filepath.Join(a, "out")
	w.chmod(out, 0o500)
	w.record("s1", a)
	size := onDisk(a)
	var perms []fs.FileMode
	got := w.remove(Scratch{Live: func() (map[string]bool, error) {
		info, err := os.Stat(out)
		if err != nil {
			t.Fatal(err)
		}
		perms = append(perms, info.Mode().Perm())
		return map[string]bool{"s1": len(perms) > 1}, nil
	}}, "s1")
	want := "emptying its scratchpad " + a + ", " + size + "\nits scratchpad " + a + " is left: the worker still runs"
	if got != want {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if !slices.Equal(perms, []fs.FileMode{0o500, 0o700}) {
		t.Errorf("asked with the folder %v, want once before the repair and once after it", perms)
	}
	if !exists(t, filepath.Join(out, "build.bin")) {
		t.Error("the folder of a session that runs was removed")
	}
}

// "about" rounds to the nearest; "at least" never above what was counted.
func TestScratchSizes(t *testing.T) {
	for n, want := range map[int64][2]string{
		999:                   {"999 B", "999 B"},
		1000:                  {"1.0 KB", "1.0 KB"},
		1099:                  {"1.1 KB", "1.0 KB"},
		1150:                  {"1.2 KB", "1.1 KB"},
		999_949:               {"999.9 KB", "999.9 KB"},
		999_950:               {"1.0 MB", "999.9 KB"},
		1_000_000:             {"1.0 MB", "1.0 MB"},
		1_999_999_999:         {"2.0 GB", "1.9 GB"},
		5_000_000_000_000_000: {"5000.0 TB", "5000.0 TB"},
	} {
		if got := sizeAbout(n, true); got != "about "+want[0] {
			t.Errorf("sizeAbout(%d, true) = %q, want about %s", n, got, want[0])
		}
		if got := sizeAbout(n, false); got != "at least "+want[1] {
			t.Errorf("sizeAbout(%d, false) = %q, want at least %s", n, got, want[1])
		}
	}
}

// Another folder put under the scratchpad's name, before qm holds it or
// after, keeps its files and permissions.
func TestScratchStaysInTheScratchpadItChecked(t *testing.T) {
	for _, when := range []string{"before it is held", "after the checks"} {
		t.Run(when, func(t *testing.T) {
			w := newScratchWorld(t)
			own, other := w.pad("one", 10), w.pad("two", 20)
			w.chmod(filepath.Join(other, "out"), 0o500)
			// It ends up under own's name: give it back its permissions there.
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(own, "out"), 0o700) })
			w.record("s1", own)
			moved := own + ".moved"
			done := false
			swap := func() {
				if done {
					return
				}
				done = true
				if err := os.Rename(own, moved); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(other, own); err != nil {
					t.Fatal(err)
				}
			}
			s := Scratch{}
			if when == "before it is held" {
				beforeSessionOpen = swap
				t.Cleanup(func() { beforeSessionOpen = func() {} })
			} else {
				s.Live = func() (map[string]bool, error) { swap(); return nil, nil }
			}
			got := w.remove(s, "s1")
			if !done {
				t.Fatal("nothing was swapped")
			}
			info, err := os.Stat(filepath.Join(own, "out"))
			if err != nil || info.Mode().Perm() != 0o500 || !full(t, own) {
				t.Errorf("the other folder changed: %v, %v; lines = %q", info, err, got)
			}
			if kept := full(t, moved); kept != (when == "before it is held") {
				t.Errorf("the checked folder left: %v; lines = %q", kept, got)
			}
		})
	}
}

// A path of another shape is said, whether or not anything is there.
func TestScratchNamesAMalformedPathWithNothingThere(t *testing.T) {
	w := newScratchWorld(t)
	uid := strconv.Itoa(os.Getuid())
	for dir, why := range map[string]string{
		filepath.Join(w.root, "s", "scratchpad"):               "it is not two folders below Claude Code's temporary folder (claude-" + uid + ")",
		filepath.Join(w.root, "s", "gone", "other"):            "its last element is not scratchpad",
		filepath.Join(w.root, "s", otherSession, "scratchpad"): "its folder is session " + otherSession + "'s",
		"gone/scratchpad": "the path is not absolute and clean",
	} {
		w.record("s1", dir)
		for _, keep := range []string{"", "its tab was left open"} {
			if got, want := w.remove(Scratch{Keep: keep}, "s1"), "its scratchpad "+dir+" is left: "+why; got != want {
				t.Errorf("lines = %q, want %q", got, want)
			}
		}
	}
}

// A repository or a worktree anywhere below a scratchpad keeps all of it: its
// files go without any proof that the work in them is anywhere else.
func TestScratchKeepsAScratchpadThatHoldsARepository(t *testing.T) {
	// Each case puts something in the scratchpad pad and returns what must
	// survive and the reason.
	const tree, bare = "it holds a git repository or worktree: ", "it holds a git repository: "
	for name, tc := range map[string]func(w scratchWorld, pad string) (kept, why string){
		"a worktree with a file not committed": func(w scratchWorld, pad string) (string, string) {
			main := filepath.Join(w.tmp, "main")
			w.mkdir(main)
			finishGit(w.t, main, "init", "-q", "-b", "main")
			finishGit(w.t, main, "commit", "-q", "--allow-empty", "-m", "start")
			wt := filepath.Join(pad, "wt")
			finishGit(w.t, main, "worktree", "add", "-q", "-b", "work", wt)
			kept := filepath.Join(wt, "uncommitted.go")
			w.write(kept, 1)
			return kept, tree + "wt/.git"
		},
		"a clone": func(w scratchWorld, pad string) (string, string) {
			finishGit(w.t, pad, "init", "-q", "-b", "main", "clone")
			return filepath.Join(pad, "clone", ".git", "HEAD"), tree + "clone/.git"
		},
		"a bare repository": func(w scratchWorld, pad string) (string, string) {
			finishGit(w.t, pad, "init", "-q", "--bare", "cache/x.git")
			return filepath.Join(pad, "cache", "x.git", "HEAD"), bare + "cache/x.git"
		},
		"a .git deep below": func(w scratchWorld, pad string) (string, string) {
			git := filepath.Join(pad, "a", "b", "c", "d", ".git")
			w.write(git, 1)
			return git, tree + "a/b/c/d/.git"
		},
		"the scratchpad is a repository": func(w scratchWorld, pad string) (string, string) {
			finishGit(w.t, pad, "init", "-q", "-b", "main")
			return filepath.Join(pad, ".git", "HEAD"), tree + ".git"
		},
		"the scratchpad is a bare repository": func(w scratchWorld, pad string) (string, string) {
			finishGit(w.t, pad, "init", "-q", "--bare")
			return filepath.Join(pad, "HEAD"), "it is a git repository itself"
		},
		// A case-insensitive disk resolves .git to these names too.
		"a .git in another case": func(w scratchWorld, pad string) (string, string) {
			git := filepath.Join(pad, "x", ".GIT")
			w.write(git, 1)
			return git, tree + "x/.GIT"
		},
		"a bare repository in another case": func(w scratchWorld, pad string) (string, string) {
			head := filepath.Join(pad, "x", "head")
			w.write(head, 1)
			w.write(filepath.Join(pad, "x", "Objects", "f"), 1)
			w.write(filepath.Join(pad, "x", "REFS", "f"), 1)
			return head, bare + "x"
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newScratchWorld(t)
			a := w.pad("one", 10)
			kept, why := tc(w, a)
			w.record("s1", a)
			// A dry run of qm finish comes before it removes a worktree, which
			// may be the one in here.
			for dry, want := range map[bool]string{
				true:  "its scratchpad " + a + " is kept while " + why,
				false: "its scratchpad " + a + " is left: " + why,
			} {
				if got := w.remove(Scratch{DryRun: dry}, "s1"); got != want {
					t.Errorf("dry %v: lines = %q, want %q", dry, got, want)
				}
			}
			if !exists(t, kept) || !full(t, a) {
				t.Errorf("it was removed: %v, %v", exists(t, kept), full(t, a))
			}
		})
	}
}

// A repository is named even when a folder that cannot be read is met first.
func TestScratchNamesTheRepositoryBeforeAnUnreadableFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.mkdir(filepath.Join(a, "x"))
	w.mkdir(filepath.Join(a, "y"))
	// The walk takes folders side by side as the scratchpad lists them: the
	// first of the two is closed and the repository goes in the other.
	dir, err := os.Open(a)
	if err != nil {
		t.Fatal(err)
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		t.Fatal(err)
	}
	names = slices.DeleteFunc(names, func(n string) bool { return n == "out" })
	locked, repo := names[0], names[1]
	w.chmod(filepath.Join(a, locked), 0)
	w.write(filepath.Join(a, repo, ".git"), 1)
	w.record("s1", a)
	want := "its scratchpad " + a + " is left: it holds a git repository or worktree: " + repo + "/.git"
	if got := w.remove(Scratch{}, "s1"); got != want || !full(t, a) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

// A repository is the reason said though the worker still runs too: it keeps
// the folder after the worker has ended.
func TestScratchNamesTheRepositoryOfARunningWorker(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.write(filepath.Join(a, "wt", ".git"), 1)
	w.record("s1", a)
	const why = "it holds a git repository or worktree: wt/.git"
	live := func() (map[string]bool, error) { return map[string]bool{"s1": true}, nil }
	for dry, want := range map[bool]string{
		true:  "its scratchpad " + a + " is kept while " + why,
		false: "its scratchpad " + a + " is left: " + why,
	} {
		if got := w.remove(Scratch{DryRun: dry, Live: live}, "s1"); got != want || !full(t, a) {
			t.Errorf("dry %v: lines = %q, want %q", dry, got, want)
		}
	}
}

// HEAD, objects and refs together make a bare repository, fewer do not.
func TestScratchEmptiesAFolderThatOnlyLooksLikeARepository(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.write(filepath.Join(a, "x", "HEAD"), 1)
	w.write(filepath.Join(a, "x", "refs", "f"), 1)
	w.write(filepath.Join(a, "git", "config"), 1)
	w.record("s1", a)
	size := onDisk(a)
	if got, want := w.remove(Scratch{}, "s1"), emptiedLines(a, size); got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

// A repository made after the first walk is found by the one right before the
// removal.
func TestScratchFindsARepositoryMadeBeforeTheRemoval(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	size := onDisk(a)
	got := w.remove(Scratch{Live: func() (map[string]bool, error) {
		w.write(filepath.Join(a, "late", ".git"), 1)
		return nil, nil
	}}, "s1")
	want := "emptying its scratchpad " + a + ", " + size + "\nits scratchpad " + a + " is left: it holds a git repository or worktree: late/.git"
	if got != want || !full(t, a) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

// Another session's record on the same folder keeps it, whoever that session
// is, and so do records that cannot be listed or read.
func TestScratchKeepsAScratchpadAnotherSessionShares(t *testing.T) {
	const has = "another session has it recorded too"
	for name, tc := range map[string]struct {
		// setup gives session s2 a record, on s1's folder a or elsewhere.
		setup func(w scratchWorld, a string, s *Scratch)
		why   string // "" when it is emptied
	}{
		"the same folder": {func(w scratchWorld, a string, _ *Scratch) { w.record("s2", a) }, has},
		"the same folder by another spelling": {func(w scratchWorld, a string, _ *Scratch) {
			alias := filepath.Join(w.tmp, "alias")
			w.link(filepath.Dir(a), alias)
			w.record("s2", filepath.Join(alias, "scratchpad"))
		}, has},
		"another folder": {func(w scratchWorld, _ string, _ *Scratch) { w.record("s2", w.pad("two", 20)) }, ""},
		"a folder that is gone": {func(w scratchWorld, _ string, _ *Scratch) {
			w.record("s2", filepath.Join(w.root, "s", "gone", "scratchpad"))
		}, ""},
		"a folder that cannot be looked at": {func(w scratchWorld, _ string, _ *Scratch) {
			loop := filepath.Join(w.tmp, "loop")
			w.link(loop, loop)
			w.record("s2", filepath.Join(loop, "scratchpad"))
		}, "another session's recorded folder could not be looked at"},
		"a record that cannot be read": {func(w scratchWorld, a string, s *Scratch) {
			s.Recorded = func(sid string) (string, error) {
				if sid == "s2" {
					return "", errors.New("s2.scratch is empty")
				}
				return a, nil
			}
			w.record("s2", a)
		}, "another session's scratchpad record could not be read"},
		"records that cannot be listed": {func(_ scratchWorld, _ string, s *Scratch) {
			s.Sessions = func() ([]string, error) { return nil, errors.New("no such thing") }
		}, "the scratchpad records could not be read: no such thing"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newScratchWorld(t)
			a := w.pad("one", 10)
			w.record("s1", a)
			s := Scratch{}
			tc.setup(w, a, &s)
			size := onDisk(a)
			for _, dry := range []bool{true, false} {
				s.DryRun = dry
				got := w.remove(s, "s1")
				want := "its scratchpad " + a + " is left: " + tc.why
				switch {
				case tc.why != "":
				case dry:
					want = "its scratchpad " + a + ", " + size + ", would be emptied if its tab is closed or gone and it does not run"
				default:
					want = emptiedLines(a, size)
				}
				if got != want {
					t.Errorf("dry %v: lines = %q, want %q", dry, got, want)
				}
			}
			if kept := full(t, a); kept != (tc.why != "") {
				t.Errorf("the file is there: %v", kept)
			}
		})
	}
}

// Two sessions that are both being finished share a folder: nobody else's.
func TestScratchEmptiesAFolderSharedByTheSessionsBeingFinished(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	w.record("s2", a)
	size := onDisk(a)
	if got, want := w.remove(Scratch{}, "s1", "s2"), emptiedLines(a, size); got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

// A record written while the folder was walked is seen right before the
// removal.
func TestScratchFindsARecordMadeBeforeTheRemoval(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	size := onDisk(a)
	got := w.remove(Scratch{Sessions: func() ([]string, error) {
		all := slices.Sorted(maps.Keys(w.recorded))
		w.record("s2", a) // there from the second listing on
		return all, nil
	}}, "s1")
	want := "emptying its scratchpad " + a + ", " + size + "\nits scratchpad " + a + " is left: another session has it recorded too"
	if got != want || !full(t, a) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

// The running sessions are read last: a worker that resumes while the records
// are read again keeps its folder.
func TestScratchAsksTheRunningSessionsAfterTheRecords(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	size := onDisk(a)
	listed := 0
	got := w.remove(Scratch{
		Sessions: func() ([]string, error) { listed++; return []string{"s1"}, nil },
		Live:     func() (map[string]bool, error) { return map[string]bool{"s1": listed > 1}, nil },
	}, "s1")
	want := "emptying its scratchpad " + a + ", " + size + "\nits scratchpad " + a + " is left: the worker still runs"
	if got != want || !full(t, a) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

// The folder is listed before the running sessions are read last, and only
// what was listed is removed: nothing is read between that and the removal.
func TestScratchRemovesWhatItListedBeforeTheRunningSessions(t *testing.T) {
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	size := onDisk(a)
	late := filepath.Join(a, "late")
	asked := 0
	got := w.remove(Scratch{Live: func() (map[string]bool, error) {
		if asked++; asked > 1 {
			w.write(late, 1)
		}
		return nil, nil
	}}, "s1")
	if want := emptiedLines(a, size); got != want {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if !exists(t, late) || exists(t, filepath.Join(a, "out")) {
		t.Errorf("late is there: %v, out is there: %v", exists(t, late), exists(t, filepath.Join(a, "out")))
	}
}

// A folder that cannot be listed for the removal is kept whole.
func TestScratchKeepsAScratchpadItCannotListForTheRemoval(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	w := newScratchWorld(t)
	a := w.pad("one", 10)
	w.record("s1", a)
	size := onDisk(a)
	listed := 0
	got := w.remove(Scratch{Sessions: func() ([]string, error) {
		if listed++; listed > 1 { // after the repair walk
			w.chmod(a, 0o300)
		}
		return []string{"s1"}, nil
	}}, "s1")
	want := "emptying its scratchpad " + a + ", " + size + "\nits scratchpad " + a + " is left: it could not be listed: "
	if !strings.HasPrefix(got, want) || !full(t, a) {
		t.Errorf("lines = %q, want %q…", got, want)
	}
}
