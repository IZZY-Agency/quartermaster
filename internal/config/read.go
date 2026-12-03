package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// MaxReadFile is the most qm reads of a settings, state or MCP config file:
// Claude Code's state file grows with its projects, so the bound is wide,
// but finite.
const MaxReadFile = 64 << 20

// ReadRegular reads the file path, following a link, when it is a regular
// file of at most max bytes. It opens without blocking, so a FIFO (whose
// open would wait for a writer) or a device is refused, not read: an error
// saying it is not a regular file. A missing file is fs.ErrNotExist, as
// os.ReadFile gives it.
func ReadRegular(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, &os.PathError{Op: "read", Path: path, Err: errors.New("not a regular file")}
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, &os.PathError{Op: "read", Path: path, Err: fmt.Errorf("larger than %d bytes", max)}
	}
	return b, nil
}
