package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/IZZY-Agency/quartermaster/internal/config"
)

// The server files qm writes live in one folder, MCPDir. qm creates and
// deletes them only through an mcpFolder: the config folder and the mcp
// folder in it must be real folders (not links) of this user that no one
// else can write, and every operation goes relative to the opened folder,
// so a link put in place of either later is not followed. Folders above
// the config folder (a moved ~/.config, say) may be links.
//
// Next to each file, NAME.json, qm keeps its ownership record, .NAME.qm-owner:
// the SHA-256 of what it wrote, and the file's inode and modification time.
// qm mcp remove deletes a file only while the record matches it, bytes and
// identity, so a file put there by hand, edited or copied in since, is kept.
// Removing, qm first moves the file to .NAME.json.qm-removing, then saves the
// config; it moves the file back when the save fails. Every move is a hard
// link then an unlink, so it never replaces a file put at its destination.
// A remove interrupted in between is finished by the next qm mcp remove NAME
// (or qm mcp add NAME); qm mcp list shows such a file and that command.

// mcpFolder is MCPDir, opened after the check.
type mcpFolder struct {
	path string
	root *os.Root
}

// unsafeFolder is a folder qm does not write its server files into: a
// link, not a folder, another user's or writable by others.
type unsafeFolder struct{ why string }

func (e unsafeFolder) Error() string { return e.why }

// maxServerFile bounds a server file qm writes and what it reads of a file
// in its folder: one limit, so qm can always read back what it wrote.
const maxServerFile = 1 << 20

func fileName(name string) string   { return name + ".json" }
func ownerName(name string) string  { return "." + name + ".qm-owner" }
func stagedName(name string) string { return "." + name + ".json.qm-removing" }

// openMCPFolder opens MCPDir after checking it and the config folder;
// create makes the mcp folder when it is missing. A missing folder is an
// error that is fs.ErrNotExist; a folder that fails the check is an
// unsafeFolder.
func openMCPFolder(create bool) (*mcpFolder, error) {
	cfgPath, err := config.Path()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(cfgPath)
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if err := ownFolder(dir, fi); err != nil {
		return nil, err
	}
	croot, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = croot.Close() }()
	if same, err := croot.Stat("."); err != nil || !os.SameFile(fi, same) {
		return nil, fmt.Errorf("%s changed while qm opened it; run the command again", dir)
	}
	if create {
		if err := croot.Mkdir("mcp", 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	mdir := filepath.Join(dir, "mcp")
	mfi, err := croot.Lstat("mcp")
	if err != nil {
		return nil, err
	}
	if err := ownFolder(mdir, mfi); err != nil {
		return nil, err
	}
	mroot, err := croot.OpenRoot("mcp")
	if err != nil {
		return nil, err
	}
	if same, err := mroot.Stat("."); err != nil || !os.SameFile(mfi, same) {
		_ = mroot.Close()
		return nil, fmt.Errorf("%s changed while qm opened it; run the command again", mdir)
	}
	return &mcpFolder{path: mdir, root: mroot}, nil
}

// ownFolder is nil when fi, of path, is a folder of this user that no one
// else can write, and not a link; else an unsafeFolder saying why.
func ownFolder(path string, fi fs.FileInfo) error {
	const after = "qm writes and deletes its server files only in a folder of its own"
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return unsafeFolder{fmt.Sprintf("%s is a link, not a folder of its own; %s: put the folder itself there, then run the command again", path, after)}
	case !fi.IsDir():
		return unsafeFolder{fmt.Sprintf("%s is not a folder; %s: move it away, then run the command again", path, after)}
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return unsafeFolder{fmt.Sprintf("%s belongs to another user; %s", path, after)}
	}
	if perm := fi.Mode().Perm(); perm&0o022 != 0 {
		return unsafeFolder{fmt.Sprintf("%s can be written by others (mode %04o); %s: chmod go-w it, then run the command again", path, perm, after)}
	}
	return nil
}

func (f *mcpFolder) close() { _ = f.root.Close() }

// at is the full path of the file base in the folder.
func (f *mcpFolder) at(base string) string { return filepath.Join(f.path, base) }

// read reads the regular file base of the folder, at most maxServerFile
// bytes, with what Lstat said of it. A missing file is fs.ErrNotExist; any
// other kind of file is an error.
func (f *mcpFolder) read(base string) ([]byte, fs.FileInfo, error) {
	fi, err := f.root.Lstat(base)
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fi, fmt.Errorf("%s is not a regular file", f.at(base))
	}
	h, err := f.root.OpenFile(base, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fi, err
	}
	defer func() { _ = h.Close() }()
	if now, err := h.Stat(); err != nil || !os.SameFile(fi, now) {
		return nil, fi, fmt.Errorf("%s changed while qm read it", f.at(base))
	}
	b, err := io.ReadAll(io.LimitReader(h, maxServerFile+1))
	if err == nil && len(b) > maxServerFile {
		err = fmt.Errorf("%s is larger than a server file qm writes", f.at(base))
	}
	return b, fi, err
}

// ownership is what an ownership record holds: the SHA-256 of the file qm
// wrote, its inode and its modification time, in nanoseconds.
type ownership struct {
	sum   string
	ino   uint64
	mtime int64
}

// inode is the inode number Lstat gave in fi, 0 when it gave none.
func inode(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}

// ownershipOf is the record of the file fi, holding data.
func ownershipOf(data []byte, fi fs.FileInfo) ownership {
	return ownership{sum: sha(data), ino: inode(fi), mtime: fi.ModTime().UnixNano()}
}

func (o ownership) text() []byte {
	return fmt.Appendf(nil, "sha256:%s\nino:%d\nmtime:%d\n", o.sum, o.ino, o.mtime)
}

// record is what the ownership record of entry name holds; ok is false
// when there is none, or one qm cannot read whole (an earlier form, say).
func (f *mcpFolder) record(name string) (o ownership, ok bool) {
	b, _, err := f.read(ownerName(name))
	if err != nil {
		return o, false
	}
	n, err := fmt.Sscanf(string(b), "sha256:%64s\nino:%d\nmtime:%d\n", &o.sum, &o.ino, &o.mtime)
	if err != nil || n != 3 || !bytes.Equal(b, o.text()) || o.ino == 0 {
		return ownership{}, false
	}
	return o, true
}

// owned is what Lstat says of the regular file base, and whether it is the
// file the ownership record of entry name says qm wrote: the same bytes, the
// same inode and the same modification time. A byte-identical copy is not.
func (f *mcpFolder) owned(name, base string) (fs.FileInfo, bool) {
	b, fi, err := f.read(base)
	rec, ok := f.record(name)
	if err != nil || !ok || ownershipOf(b, fi) != rec {
		return fi, false
	}
	return fi, true
}

// writeNew creates base in the folder, mode 0600, exclusively, with data;
// it returns what Lstat says of the file it made, once written (nil when it
// made none).
func (f *mcpFolder) writeNew(base string, data []byte) (fs.FileInfo, error) {
	h, err := f.root.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	made, err := h.Stat()
	if err == nil {
		_, err = h.Write(data)
	}
	if err == nil {
		err = h.Sync()
	}
	if err == nil {
		var now fs.FileInfo
		if now, err = h.Stat(); err == nil {
			made = now
		}
	}
	if cerr := h.Close(); err == nil {
		err = cerr
	}
	return made, err
}

// removeIfSame deletes base when it is still the file made, and reports
// whether it did.
func (f *mcpFolder) removeIfSame(base string, made fs.FileInfo) bool {
	if now, err := f.root.Lstat(base); err == nil && made != nil && os.SameFile(made, now) {
		return f.root.Remove(base) == nil
	}
	return false
}

// move gives the file from, which must be the file want, the name to, and
// never replaces a file at to: it links the file at to, which fails (an
// error that is fs.ErrExist) when to exists, then unlinks from while it is
// still that file. On any error nothing is lost: the file keeps a name.
func (f *mcpFolder) move(from, to string, want fs.FileInfo) error {
	if err := f.root.Link(from, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s was put there since, so qm kept it: %w", f.at(to), fs.ErrExist)
		}
		return err
	}
	dst, err := f.root.Lstat(to)
	if err != nil || !os.SameFile(want, dst) {
		// The file at from changed before the link: undo the link.
		f.removeIfSame(to, dst)
		return fmt.Errorf("%s changed while qm moved it", f.at(from))
	}
	if !f.removeIfSame(from, dst) {
		return fmt.Errorf("%s changed while qm moved it to %s; both are kept", f.at(from), f.at(to))
	}
	return nil
}

// create writes the server file of entry name and its ownership record.
// rollback removes both again while they are the ones this call made. A
// file larger than maxServerFile is refused before anything is written.
func (f *mcpFolder) create(name string, data []byte) (rollback func(), err error) {
	if len(data) > maxServerFile {
		return nil, fmt.Errorf("the server file of %s would be %d bytes, more than the %d qm writes", name, len(data), maxServerFile)
	}
	base := fileName(name)
	made, err := f.writeNew(base, data)
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("%s exists, though %s is not in the catalogue: a file left from an earlier entry; delete it (or move it away), then run qm mcp add again", f.at(base), name)
	}
	var owner fs.FileInfo
	rollback = func() {
		f.removeIfSame(ownerName(name), owner)
		f.removeIfSame(base, made)
	}
	if err == nil {
		// A record left without its file protects nothing: replace it.
		if err = f.root.Remove(ownerName(name)); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	if err == nil {
		owner, err = f.writeNew(ownerName(name), ownershipOf(data, made).text())
	}
	if err != nil {
		rollback()
		return nil, err
	}
	return rollback, nil
}

// finishRemove deletes what an interrupted qm mcp remove of entry name left
// after its config was saved: the file it had set aside, while the record
// says qm wrote it, and the record. Run only when name is not in the
// catalogue and its file is gone; it reports whether it deleted the file.
func (f *mcpFolder) finishRemove(name string) bool {
	if _, err := f.root.Lstat(fileName(name)); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	deleted := false
	if fi, ok := f.owned(name, stagedName(name)); ok {
		deleted = f.removeIfSame(stagedName(name), fi)
	}
	if _, err := f.root.Lstat(stagedName(name)); errors.Is(err, fs.ErrNotExist) {
		_ = f.root.Remove(ownerName(name))
	}
	return deleted
}

// recoverRemove puts back the file of entry name that an interrupted qm mcp
// remove set aside before it could save the config: the entry is still
// there, so its file must be too. A file put at its path since is kept, and
// the error names both.
func (f *mcpFolder) recoverRemove(name string) error {
	live, err := f.root.Lstat(fileName(name))
	if err == nil {
		// A move cut between its link and its unlink left the file under
		// both names: the entry is there, so the set-aside name goes.
		if fi, ok := f.owned(name, stagedName(name)); ok && os.SameFile(live, fi) {
			f.removeIfSame(stagedName(name), fi)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	fi, ok := f.owned(name, stagedName(name))
	if !ok {
		return nil
	}
	return f.move(stagedName(name), fileName(name), fi)
}

// errStagedChanged is the error of a set-aside file that is no longer the one
// qm moved there.
var errStagedChanged = errors.New("the set-aside file changed")

// stillStaged reports whether the set-aside file of entry name is still the
// file want that qm moved there, and unchanged: its record matches it,
// bytes, inode and modification time.
func (f *mcpFolder) stillStaged(name string, want fs.FileInfo) bool {
	now, ok := f.owned(name, stagedName(name))
	return ok && os.SameFile(want, now)
}

// staged lists the entries whose file an interrupted qm mcp remove set
// aside: each .NAME.json.qm-removing in the folder, by NAME.
func (f *mcpFolder) staged() []string {
	d, err := f.root.Open(".")
	if err != nil {
		return nil
	}
	defer func() { _ = d.Close() }()
	all, _ := d.Readdirnames(-1)
	var names []string
	for _, n := range all {
		if name, ok := strings.CutSuffix(strings.TrimPrefix(n, "."), ".json.qm-removing"); ok && strings.HasPrefix(n, ".") && config.ValidMCPName(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
