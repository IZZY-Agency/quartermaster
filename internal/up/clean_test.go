package up

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const oldReviewID = "20261001-101010-aaaaaa"

// reviewsWorld is a reviews folder with one ended review last written 40 days
// ago, beside elsewhere, a folder with one of the same name. lines are what
// was said.
type reviewsWorld struct {
	OldReviews
	job, elsewhere string
	lines          *[]string
}

func newReviewsWorld(t *testing.T) reviewsWorld {
	t.Helper()
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := reviewsWorld{elsewhere: filepath.Join(state, "elsewhere"), lines: &[]string{}}
	w.OldReviews = OldReviews{
		Dir: filepath.Join(state, "reviews"), Days: 30, Now: time.Now(),
		Projects: []string{"p"},
		Say:      func(line string) { *w.lines = append(*w.lines, line) },
	}
	w.job = filepath.Join(w.Dir, oldReviewID)
	reviewAt(t, w.job)
	reviewAt(t, filepath.Join(w.elsewhere, oldReviewID))
	return w
}

func reviewAt(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"job.json": `{"id":"` + filepath.Base(dir) + `","up_project":"p"}`, "status": "done\na warning\n", "sub/log": "text"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-40 * 24 * time.Hour)
	for _, name := range []string{"job.json", "status", "sub/log", "sub", "."} {
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func (w reviewsWorld) said() string { return strings.Join(*w.lines, "\n") }

func must(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestOldReviewsGo(t *testing.T) {
	w := newReviewsWorld(t)
	w.DryRun = true
	would, stayed := w.Remove()
	if stayed || would.Size == 0 || !isDir(w.job) || !strings.Contains(w.said(), "would remove review folder "+oldReviewID) {
		t.Errorf("dry: would %v, stayed %v, said %s", would, stayed, w.said())
	}
	w.DryRun = false
	removed, stayed := w.Remove()
	if stayed || removed != would || !gone(w.job) || !isDir(w.Dir) {
		t.Errorf("removed %v (dry %v), stayed %v, said %s", removed, would, stayed, w.said())
	}
}

// What is no review folder of qm's own making is not removed, nor read
// through a link; none of it was promised.
func TestOldReviewsLeavesWhatIsNotAPlainFolder(t *testing.T) {
	for name, tc := range map[string]struct {
		do   func(t *testing.T, w reviewsWorld)
		want string
	}{
		"the reviews folder is a link now": {func(t *testing.T, w reviewsWorld) {
			must(t, os.Rename(w.Dir, w.Dir+"-was"), os.Symlink(w.elsewhere, w.Dir))
		}, "reviews is a link"},
		"the review is a link now": {func(t *testing.T, w reviewsWorld) {
			must(t, os.Rename(w.job, w.Dir+"-was"), os.Symlink(filepath.Join(w.elsewhere, oldReviewID), w.job))
		}, ""},
		"its status is a link": {func(t *testing.T, w reviewsWorld) {
			must(t, os.Rename(filepath.Join(w.job, "status"), filepath.Join(w.job, "s")), os.Symlink("s", filepath.Join(w.job, "status")))
			at := time.Now().Add(-40 * 24 * time.Hour).Format("200601021504")
			must(t, exec.Command("touch", "-h", "-t", at, filepath.Join(w.job, "status"), w.job).Run())
		}, "its status was not read"},
		"its job file is a pipe": {func(t *testing.T, w reviewsWorld) {
			job := filepath.Join(w.job, "job.json")
			must(t, os.Remove(job), syscall.Mkfifo(job, 0o600))
		}, "whose they are is not known"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newReviewsWorld(t)
			tc.do(t, w)
			removed, stayed := w.Remove()
			if stayed || removed.Size != 0 || !strings.Contains(w.said(), tc.want) || strings.Contains(w.said(), "removing") {
				t.Errorf("removed %v, stayed %v, said %s", removed, stayed, w.said())
			}
			if _, err := os.Stat(filepath.Join(w.elsewhere, oldReviewID, "sub", "log")); err != nil {
				t.Error(err)
			}
		})
	}
}

// rewriteJob changes the job file and keeps its age.
func rewriteJob(w reviewsWorld, text string) error {
	job, at := filepath.Join(w.job, "job.json"), time.Now().Add(-40*24*time.Hour)
	if err := os.WriteFile(job, []byte(text), 0o600); err != nil {
		return err
	}
	return os.Chtimes(job, at, at)
}

// What changes between the line that a review goes and its removal keeps it,
// or what is in its place, and says that something stayed.
func TestOldReviewsLooksAgainRightBefore(t *testing.T) {
	for name, tc := range map[string]struct {
		do   func(w reviewsWorld) error
		want string
		kept string // where all of the review's own content is still, beside elsewhere
	}{
		"it runs again": {func(w reviewsWorld) error {
			status := filepath.Join(w.job, "status")
			info, err := os.Stat(status)
			if err != nil {
				return err
			}
			if err := os.WriteFile(status, []byte("running\n"), 0o600); err != nil {
				return err
			}
			return os.Chtimes(status, info.ModTime(), info.ModTime())
		}, `its status is "running"`, "reviews/" + oldReviewID},
		"its job file is another review's": {func(w reviewsWorld) error {
			return rewriteJob(w, `{"id":"20261001-101010-bbbbbb","up_project":"p"}`)
		}, "its job file is of review", "reviews/" + oldReviewID},
		"its job file names another project": {func(w reviewsWorld) error {
			return rewriteJob(w, `{"id":"`+oldReviewID+`","up_project":"q"}`)
		}, `its job file names project "q"`, "reviews/" + oldReviewID},
		"it is written to": {func(w reviewsWorld) error {
			return os.WriteFile(filepath.Join(w.job, "new"), nil, 0o600)
		}, "it was just written to", "reviews/" + oldReviewID},
		"a link takes its place": {func(w reviewsWorld) error {
			if err := os.Rename(w.job, w.Dir+"-was"); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(w.elsewhere, oldReviewID), w.job)
		}, "it was replaced meanwhile", "reviews-was"},
		"it is moved away": {func(w reviewsWorld) error {
			return os.Rename(w.job, w.Dir+"-was")
		}, "it was replaced meanwhile", "reviews-was"},
		"the reviews folder is a link now": {func(w reviewsWorld) error {
			if err := os.Rename(w.Dir, w.Dir+"-was"); err != nil {
				return err
			}
			return os.Symlink(w.elsewhere, w.Dir)
		}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newReviewsWorld(t)
			old := beforeReviewRemoval
			t.Cleanup(func() { beforeReviewRemoval = old })
			beforeReviewRemoval = func(id string) {
				if id != oldReviewID {
					t.Errorf("removing %s", id)
				}
				must(t, tc.do(w))
			}
			removed, stayed := w.Remove()
			if stayed != (tc.want != "") || stayed != (removed.Size == 0) || !strings.Contains(w.said(), tc.want) {
				t.Errorf("removed %v, stayed %v, said %s", removed, stayed, w.said())
			}
			if _, err := os.Stat(filepath.Join(w.elsewhere, oldReviewID, "sub", "log")); err != nil {
				t.Error(err)
			}
			for _, name := range []string{"job.json", "status", "sub/log"} {
				if _, err := os.Stat(filepath.Join(filepath.Dir(w.Dir), tc.kept, name)); tc.kept != "" && err != nil {
					t.Error(err)
				}
			}
		})
	}
}

// Of a review that did not go whole its status and job file stay, so a later
// run still knows it for an ended one.
func TestOldReviewsKeepsTheStatusOfAPartlyRemovedReview(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root removes what is in a folder it cannot write")
	}
	w := newReviewsWorld(t)
	sub := filepath.Join(w.job, "sub")
	must(t, os.Chmod(sub, 0o500))
	t.Cleanup(func() { _ = os.Chmod(sub, 0o700) })
	removed, stayed := w.Remove()
	if !stayed || removed.Size != 0 || !strings.Contains(w.said(), "not all of it was removed") {
		t.Errorf("removed %v, stayed %v, said %s", removed, stayed, w.said())
	}
	for _, name := range []string{"status", "job.json"} {
		if _, err := os.Stat(filepath.Join(w.job, name)); err != nil {
			t.Error(err)
		}
	}
}
