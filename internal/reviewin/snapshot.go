package reviewin

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/IZZY-Agency/quartermaster/internal/gitcmd"
)

// The project memory a reviewer gets is that of the base of the change: what
// the project had recorded before it. qm takes it out of git into a folder of
// its own, so lb never runs in the checkout under review, and reads nothing
// that the change, or an untracked file, could have put there.

const (
	maxConfig        = 64 << 10 // the most bytes of lorebook.toml qm reads
	maxSnapshot      = 32 << 20 // the most bytes of memory qm writes out
	maxSnapshotFiles = 10000
	defaultRoot      = ".lorebook" // the export root when lorebook.toml names none
)

// maxListing is the most bytes of git's listing of the memory qm reads: far
// past maxSnapshotFiles entries. Tests lower it.
var maxListing = 4 << 20

// noMemoryAtBase is why there is no memory when the base of the change keeps
// none.
const noMemoryAtBase = "no project memory at the base of this change"

// treeFile is a file of a commit's tree.
type treeFile struct {
	mode, id, path string
	size           int
}

// regular reports whether f is an ordinary file, not a link or a submodule.
func (f treeFile) regular() bool { return f.mode == "100644" || f.mode == "100755" }

// baseMemory is the memory the base commit of the change keeps: the files to
// write out for lb, lorebook.toml first, or why there are none.
func baseMemory(ctx context.Context, top, base string) (files []treeFile, why string) {
	config, err := lsTree(ctx, top, base, MemoryConfig)
	switch {
	case err != nil:
		return nil, unreadable(err)
	case len(config) == 0:
		return nil, noMemoryAtBase
	case len(config) != 1 || config[0].path != MemoryConfig || !config[0].regular():
		return nil, MemoryConfig + " at the base of this change is not a regular file"
	case config[0].size > maxConfig:
		return nil, MemoryConfig + " at the base of this change is larger than " + size(maxConfig)
	}
	var text bytes.Buffer
	if err := blobs(ctx, top, config, func(_ treeFile, data []byte) error { text.Write(data); return nil }); err != nil {
		return nil, unreadable(err)
	}
	root, why := exportRoot(text.Bytes())
	if why != "" {
		return nil, why
	}
	export, err := lsTree(ctx, top, base, root)
	switch {
	case err != nil:
		return nil, unreadable(err)
	case len(export) == 0:
		return nil, nothingRecorded
	case len(export) > maxSnapshotFiles:
		return nil, fmt.Sprintf("the memory has more than %d files", maxSnapshotFiles)
	}
	total := 0
	for _, f := range export {
		// A link written out could lead lb anywhere.
		if !f.regular() || !strings.HasPrefix(f.path, root+"/") || !filepath.IsLocal(f.path) {
			return nil, fmt.Sprintf("the memory at the base of this change holds %q, which is not a regular file in its folder", f.path)
		}
		if total += f.size; total > maxSnapshot {
			return nil, "the memory is larger than " + size(maxSnapshot)
		}
	}
	// A lorebook.toml inside the export root is written once.
	export = slices.DeleteFunc(export, func(f treeFile) bool { return f.path == MemoryConfig })
	return append(config, export...), ""
}

// unreadable is why there is no memory when git failed to read it.
func unreadable(err error) string {
	if errors.Is(err, errAnswerTooLarge) {
		return "the memory at the base of this change is larger than qm reads"
	}
	return fmt.Sprintf("the base of this change cannot be read: %v", err)
}

// snapshotGit runs one git read for the capture, bounded as lb is: its output
// up to max bytes. It never fetches.
func snapshotGit(ctx context.Context, top string, stdin io.Reader, max int, args ...string) ([]byte, error) {
	cmd := gitcmd.Command(context.Background(), top, args...) // bounded ends it
	// A partial clone would fetch a missing object, writing into the
	// repository. The first name is git 2.45's; with no protocol allowed, the
	// fetch of an older git fails too.
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	cmd.Stdin = stdin
	out, said, err := bounded(ctx, cmd, max)
	if err != nil {
		said, _, _ = strings.Cut(strings.TrimSpace(said), "\n")
		return nil, fmt.Errorf("git: %w: %s", err, said)
	}
	return out, nil
}

// writeSnapshot writes files into dir as regular files.
func writeSnapshot(ctx context.Context, top, dir string, files []treeFile) error {
	return blobs(ctx, top, files, stage(ctx, dir))
}

// stage writes one file of the snapshot into dir, unless ctx has ended: many
// files, or deep folders, take as long as they take, whatever git did.
func stage(ctx context.Context, dir string) func(treeFile, []byte) error {
	return func(f treeFile, data []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		to := filepath.Join(dir, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		// Never over a file: two names can be one on this file system.
		out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, werr := out.Write(data)
		return errors.Join(werr, out.Close())
	}
}

// lsTree lists the files of commit at path, which is taken literally: the file
// itself, or every file under the folder.
func lsTree(ctx context.Context, top, commit, path string) ([]treeFile, error) {
	out, err := snapshotGit(ctx, top, nil, maxListing, "--literal-pathspecs", "ls-tree", "-r", "-z", "-l", "--full-tree", "--end-of-options", commit, "--", path)
	if err != nil {
		return nil, err
	}
	var files []treeFile
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if entry == "" {
			continue
		}
		meta, name, ok := strings.Cut(entry, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 {
			return nil, fmt.Errorf("git ls-tree: unexpected entry %q", entry)
		}
		// A submodule has no size ("-"), and is refused by its mode.
		n, _ := strconv.Atoi(f[3])
		files = append(files, treeFile{mode: f[0], id: f[2], path: name, size: n})
	}
	return files, nil
}

// errMissing is an object git does not have here, as in a partial clone.
var errMissing = errors.New("an object of the memory is not in this clone, and qm fetches none")

// blobs gives each the content of every file of files, as git stores it: no
// filter or conversion of the repository's attributes is applied.
func blobs(ctx context.Context, top string, files []treeFile, each func(treeFile, []byte) error) error {
	var ids strings.Builder
	max := 0
	for _, f := range files {
		ids.WriteString(f.id + "\n")
		max += f.size + 200 // and the line before each
	}
	out, err := snapshotGit(ctx, top, strings.NewReader(ids.String()), max, "cat-file", "--batch")
	if err != nil {
		return err
	}
	r := bufio.NewReader(bytes.NewReader(out))
	for _, f := range files {
		head, err := r.ReadString('\n')
		if head == f.id+" missing\n" {
			return fmt.Errorf("%s: %w", f.path, errMissing)
		}
		if err != nil || head != fmt.Sprintf("%s blob %d\n", f.id, f.size) {
			return fmt.Errorf("git cat-file: unexpected answer %q for %s", head, f.path)
		}
		data := make([]byte, f.size+1) // and the newline after it
		if _, err := io.ReadFull(r, data); err != nil {
			return fmt.Errorf("git cat-file: %s: %w", f.path, err)
		}
		if err := each(f, data[:f.size]); err != nil {
			return err
		}
	}
	return nil
}

var (
	tomlTable = regexp.MustCompile(`^(\[\[?)[ \t]*([A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*)[ \t]*(\]\]?)[ \t]*(?:#.*)?$`)
	tomlPair  = regexp.MustCompile(`^([A-Za-z0-9_-]+)[ \t]*=[ \t]*(.+)$`)
	// A value on one line: a string without escapes, a number, a boolean, or
	// an array of such strings.
	tomlString = `(?:"[^"\\]*"|'[^']*')`
	tomlValue  = regexp.MustCompile(`^(` + tomlString + `|[+-]?[0-9_]+|true|false|\[[ \t]*(?:` + tomlString + `[ \t]*(?:,[ \t]*` + tomlString + `[ \t]*)*,?[ \t]*)?\])[ \t]*(?:#.*)?$`)
)

// exportRoot reads the export root from the text of lorebook.toml, or says why
// qm does not take the memory. It is not a TOML parser: it reads the plain
// forms only, and every line it cannot read for certain refuses the file, so
// that no spelling of a root or of an include gets past it.
func exportRoot(text []byte) (root, why string) {
	uncertain := func(line int) (string, string) {
		return "", fmt.Sprintf("line %d of %s cannot be read for certain", line, MemoryConfig)
	}
	include := MemoryConfig + " includes other memories"
	s := strings.ReplaceAll(string(text), "\r\n", "\n")
	root, table, set := defaultRoot, false, false
	for i, line := range strings.Split(s, "\n") {
		if !utf8.ValidString(line) || strings.ContainsFunc(line, func(r rune) bool { return r != '\t' && (r < 0x20 || r == 0x7f) }) {
			return uncertain(i + 1)
		}
		line = strings.Trim(line, " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if m := tomlTable.FindStringSubmatch(line); m != nil {
			if len(m[1]) != len(m[3]) {
				return uncertain(i + 1)
			}
			if first, _, _ := strings.Cut(m[2], "."); first == "include" {
				return "", include
			}
			table = true
			continue
		}
		m := tomlPair.FindStringSubmatch(line)
		if m == nil {
			return uncertain(i + 1)
		}
		v := tomlValue.FindStringSubmatch(m[2])
		if v == nil {
			return uncertain(i + 1)
		}
		if m[1] == "include" {
			return "", include
		}
		if m[1] != "root" || table {
			continue
		}
		if set {
			return uncertain(i + 1)
		}
		set = true
		value := v[1]
		if value[0] != '"' && value[0] != '\'' {
			value = ""
		} else {
			value = value[1 : len(value)-1]
		}
		if value == "" || path.IsAbs(value) || strings.Contains(value, `\`) ||
			slices.Contains(strings.Split(value, "/"), "..") || path.Clean(value) == "." {
			return "", "the export root in " + MemoryConfig + " is not a folder inside the repository"
		}
		root = path.Clean(value)
	}
	return root, ""
}
