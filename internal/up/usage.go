package up

import (
	"errors"
	"io/fs"
	"path/filepath"
	"syscall"
	"time"
)

// Usage is what a folder takes on disk, as du counts it: the blocks allocated
// to its files, folders and links, links not followed, a file with several
// names in it once. Written is when anything in it was last written. Partial
// says not all of it could be read, so Size is at least that.
type Usage struct {
	Size    int64
	Written time.Time
	Partial bool
}

// Plus is u and o together.
func (u Usage) Plus(o Usage) Usage {
	if o.Written.After(u.Written) {
		u.Written = o.Written
	}
	return Usage{u.Size + o.Size, u.Written, u.Partial || o.Partial}
}

// String is the size in words: "about 1.2 GB" (sizeAbout).
func (u Usage) String() string { return sizeAbout(u.Size, !u.Partial) }

// tally adds up what a walk of one folder finds.
type tally struct {
	Usage
	linked map[[2]any]bool // the files with several names, by device and inode
}

func (t *tally) add(info fs.FileInfo) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Partial = true
		return
	}
	if !info.IsDir() && st.Nlink > 1 {
		id := [2]any{st.Dev, st.Ino}
		if t.linked[id] {
			return
		}
		if t.linked == nil {
			t.linked = map[[2]any]bool{}
		}
		t.linked[id] = true
	}
	// Blocks are of 512 bytes, whatever the file system's own are.
	t.Usage = t.Plus(Usage{Size: st.Blocks * 512, Written: info.ModTime()})
}

// walked is what measure found, and how many folders it left out.
type walked struct {
	Usage
	skipped int
}

// measure walks the folder dir and leaves out the folders below it that apart
// names, by their resolved paths: they are measured on their own. It only
// reads.
func measure(dir string, apart map[string]bool) walked {
	var t tally
	var w walked
	dir = realPath(dir)
	_ = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if path != dir && errors.Is(err, fs.ErrNotExist) {
			return nil // deleted during the walk: it takes nothing
		}
		if err != nil {
			t.Partial = true
			return nil // what can be read still counts
		}
		if path != dir && e.IsDir() && apart[path] {
			w.skipped++
			return fs.SkipDir
		}
		info, err := e.Info()
		if err != nil {
			t.Partial = t.Partial || path == dir || !errors.Is(err, fs.ErrNotExist)
			return nil
		}
		t.add(info)
		return nil
	})
	w.Usage = t.Usage
	return w
}
