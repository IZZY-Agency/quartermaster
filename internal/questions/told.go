package questions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// A worker's question is told once (#186): to the worker that asked it, by
// its qm questions wait, or to the coordinator, by the watch that takes it
// over when no one waits for it. Whoever tells it claims it here first, with
// who it is: the watch prints a ruling for the coordinator only of what a
// waiter told, and takes over again what a watch claimed but did not report.

// toldName is the marks' file in the project's questions folder.
const toldName = ".told.json"

// Who claimed a told mark.
const (
	ByWaiter = "waiter" // a worker's qm questions wait: the worker was told
	ByWatch  = "watch"  // the coordinator's watch: the question became its own
)

// ToldMark is a claimed mark: the stamp it was claimed for and by whom.
type ToldMark struct {
	At int64  `json:"at"`
	By string `json:"by"`
}

// ToldMarks is the project's told marks, by key.
type ToldMarks map[string]ToldMark

// resetKey holds the moment the marks started again after damage: every
// stamp up to it counts as told, so no old answer is told twice.
const resetKey = "reset"

// Get is key's mark for stamp, and whether it is told: marked with that
// stamp, or a stamp no later than a reset (read as told to its asker).
func (m ToldMarks) Get(key string, stamp int64) (ToldMark, bool) {
	if t, ok := m[key]; ok && t.At == stamp {
		return t, true
	}
	if r, ok := m[resetKey]; ok && stamp <= r.At {
		return ToldMark{At: stamp, By: ByWaiter}, true
	}
	return ToldMark{}, false
}

// AnswerKey is the told mark of question id's answer; its stamp is the
// answer's time in Unix nanoseconds.
func AnswerKey(id string) string { return "answer:" + id }

// DiscussionKey is the told mark of question id's set-aside; its stamp is
// the discussion's first moment in Unix nanoseconds.
func DiscussionKey(id string) string { return "discussion:" + id }

// Told reads the project's told marks. None when there is no file yet.
func Told(project string) (ToldMarks, error) {
	dir, err := Dir(project)
	if err != nil {
		return nil, err
	}
	return readTold(dir)
}

// errToldDamaged is a marks file that is not marks.
var errToldDamaged = errors.New("told marks: damaged")

func readTold(dir string) (ToldMarks, error) {
	m := ToldMarks{}
	f, err := os.OpenFile(filepath.Join(dir, toldName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("told marks: %w", err)
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("told marks: not a regular file")
	}
	b, err := readCapped(f)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errToldDamaged, err)
	}
	if err := decodeOne(b, &m, false); err != nil {
		return nil, fmt.Errorf("%w: %v", errToldDamaged, err)
	}
	return m, nil
}

// ClaimTold marks key with stamp for by (ByWaiter or ByWatch) under the
// folder's lock, unless it holds that stamp already: claimed says this call
// marked it, holder who holds the mark now. A damaged file is set aside
// (.told.json.bad-UNIXNANO) and the marks start again from a reset, which
// counts every earlier stamp as told: one crash neither fails every claim
// after it nor tells an old answer twice.
func ClaimTold(ctx context.Context, project, key string, stamp int64, by string) (claimed bool, holder string, err error) {
	claimed, holder, _, err = ClaimToldReport(ctx, project, key, stamp, by)
	return claimed, holder, err
}

// ClaimToldReport is ClaimTold, and says when this very call set a damaged
// file aside: kept is the path it was kept at, "" when there was no reset.
// A reset counts every earlier stamp as told, so an answer given before it
// and not yet told is never told: the caller says so, once, as it is the
// only call that sees the reset.
func ClaimToldReport(ctx context.Context, project, key string, stamp int64, by string) (claimed bool, holder, kept string, err error) {
	if by != ByWaiter && by != ByWatch {
		return false, "", "", fmt.Errorf("told marks: unknown claimer %q", by)
	}
	dir, err := Dir(project)
	if err != nil {
		return false, "", "", err
	}
	unlock, err := lock(ctx, dir)
	if err != nil {
		return false, "", "", err
	}
	defer unlock()
	m, err := readTold(dir)
	reset := false
	if errors.Is(err, errToldDamaged) {
		bad := toldName + ".bad-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if rerr := os.Rename(filepath.Join(dir, toldName), filepath.Join(dir, bad)); rerr != nil {
			return false, "", "", err
		}
		kept = filepath.Join(dir, bad)
		m, err, reset = ToldMarks{resetKey: {At: time.Now().UnixNano(), By: resetKey}}, nil, true
	}
	if err != nil {
		return false, "", "", err
	}
	got, told := m.Get(key, stamp)
	if told && !reset {
		return false, got.By, "", nil
	}
	if !told {
		m[key] = ToldMark{At: stamp, By: by}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return false, "", "", err
	}
	if err := writeSynced(dir, toldName, append(b, '\n')); err != nil {
		return false, "", kept, err
	}
	if told {
		return false, got.By, kept, nil // the reset is kept; the stamp was told before it
	}
	return true, by, kept, nil
}

// writeSynced writes data as dir/name: a 0600 temporary file, synced, then
// renamed over it, and the folder synced, as write does a question.
func writeSynced(dir, name string, data []byte) (err error) {
	tmp, err := os.CreateTemp(dir, "."+name+"-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
