package reviewin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/problem"
)

// A project can keep its memory, the decisions and rules recorded for its
// code, in lorebook (command lb). A reviewer cannot ask for it itself: the
// Codex reviewer runs read-only, where lb cannot write its store, and the
// Claude reviewer has no shell. So qm, which runs outside their sandbox, asks
// for the changed files and hands over the answer as one more file. It asks
// about the memory at the base of the change (snapshot.go), in an environment
// of its own.

// MemoryFile is the name of the file of a review's folder that holds what the
// project's memory says about the changed files.
const MemoryFile = "memory.md"

// MemoryConfig is the file at a repository's top that says it keeps its
// memory in lorebook.
const MemoryConfig = "lorebook.toml"

const (
	maxMemoryFiles  = 200     // the most changed files lb is asked about
	memoryBudget    = 2000    // the tokens lb is asked to answer with
	maxMemoryBudget = 8000    // the most tokens asked for when the mandatory rules need more
	maxMemory       = 1 << 20 // the most bytes qm takes of an answer, and of stderr
)

// memoryPath is the PATH lb runs with: system folders only, where git is.
const memoryPath = "/usr/bin:/bin:/usr/sbin:/sbin"

// memoryTimeout is how long qm takes for the memory, git and every call of lb
// together. Tests lower it.
var memoryTimeout = 10 * time.Second

// nothingRecorded is why there is no memory when the project recorded nothing
// for the files: the usual case, and no failure.
const nothingRecorded = "nothing recorded for the changed files"

// lbRefusal is the exit code of lb context when it has nothing for the files,
// and when the mandatory rules do not fit the budget.
const lbRefusal = 6

// WriteMemory writes into dir, the review's folder, what the project's memory
// at the base of the change says about the changed files, as MemoryFile. It
// never fails: a review runs without the memory as it does with it, so when
// there is none to hand over it writes no file. It returns the lines for the
// job's log: why there is no file, and on a line of its own what could not be
// removed from dir; "" when there is nothing to say, or when the change was
// not read by BuildChange.
func (c *Change) WriteMemory(dir string) (note string) {
	if c.top == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), memoryTimeout)
	defer cancel()
	data, why, left := c.memory(ctx, dir)
	// The deadline decides first: what ended past it says nothing.
	if why == "" || ctx.Err() != nil {
		if why = writeMemoryFile(ctx, dir, data); ctx.Err() != nil {
			why = fmt.Sprintf("the capture did not end within %v", memoryTimeout)
		}
	}
	var lines []string
	// An error can quote lb at any length, and in any bytes: each line is cut
	// by itself, so a long one cannot push out the other.
	say := func(line string) { lines = append(lines, problem.Cut(line)) }
	handed := "review memory: "
	if why != "" {
		say("review memory: none, " + why)
	} else {
		handed += "handed over, but "
	}
	if left != nil {
		say(fmt.Sprintf("%sits temporary folder could not be removed: %v", handed, left))
	}
	return strings.Join(lines, "\n")
}

// writeMemoryFile writes dir/MemoryFile whole or not at all, and not once ctx
// has ended, and returns why it could not.
func writeMemoryFile(ctx context.Context, dir string, data []byte) (why string) {
	f, err := os.CreateTemp(dir, MemoryFile+".*") // mode 0600
	if err == nil {
		_, werr := f.Write(data)
		// Publishing is the last step: a capture out of time has none.
		if err = errors.Join(werr, f.Close(), ctx.Err()); err == nil {
			err = os.Rename(f.Name(), filepath.Join(dir, MemoryFile))
		}
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}
	if err != nil {
		return fmt.Sprintf("%s cannot be written: %v", MemoryFile, err)
	}
	return ""
}

// memory is the content of MemoryFile, or why there is none. It works in a
// folder of its own inside dir, which it removes; left is why it could not.
func (c *Change) memory(ctx context.Context, dir string) (data []byte, why string, left error) {
	switch {
	case c.MemoryOff:
		return nil, "review.memory is false", nil
	case c.Summary.Base == "":
		return nil, "the change has no base commit", nil
	}
	files, why := baseMemory(ctx, c.top, c.Summary.Base)
	if why != "" {
		return nil, why, nil
	}
	// lb reads a backslash as a slash, so it would answer about another file.
	if slices.ContainsFunc(c.Paths, func(p string) bool { return strings.Contains(p, `\`) }) {
		return nil, "a changed file has a backslash in its name, which lb reads as a slash", nil
	}
	lb, why := findLB(c.top)
	if why != "" {
		return nil, why, nil
	}
	scratch, err := os.MkdirTemp(dir, "memory-")
	if err != nil {
		return nil, fmt.Sprintf("the memory cannot be written out: %v", err), nil
	}
	defer func() { left = os.RemoveAll(scratch) }()
	snapshot, home, tmp := filepath.Join(scratch, "snapshot"), filepath.Join(scratch, "home"), filepath.Join(scratch, "tmp")
	for _, d := range []string{snapshot, home, tmp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return nil, fmt.Sprintf("the memory cannot be written out: %v", err), nil
		}
	}
	if err := writeSnapshot(ctx, c.top, snapshot, files); err != nil {
		if errors.Is(err, errMissing) {
			return nil, unreadable(err), nil
		}
		return nil, fmt.Sprintf("the memory cannot be written out: %v", err), nil
	}
	// Built from nothing: lb gets none of qm's environment. It keeps its store
	// under HOME or an XDG folder, by the platform, so all of them are here.
	env := []string{
		"PATH=" + memoryPath, "HOME=" + home, "TMPDIR=" + tmp,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_STATE_HOME=" + filepath.Join(home, "state"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		// The job folder may lie inside a repository (a home folder under git).
		"GIT_CEILING_DIRECTORIES=" + scratch,
	}
	data, why = askLB(ctx, lb, snapshot, env, c.Paths)
	return data, why, nil
}

// findLB is the lb qm runs, by its path with links resolved: the one on PATH,
// which must not be code of the change under review.
func findLB(top string) (lb, why string) {
	found, err := exec.LookPath("lb")
	switch {
	case errors.Is(err, exec.ErrDot) || err == nil && !filepath.IsAbs(found):
		return "", "lb is found through a relative PATH entry, which qm does not run"
	case err != nil:
		return "", "lb is not on PATH"
	}
	real, err := filepath.EvalSymlinks(found)
	if err != nil {
		return "", fmt.Sprintf("lb cannot be resolved: %v", err)
	}
	if inside(top, found) || inside(top, real) {
		return "", "the lb on PATH is inside the repository under review"
	}
	return real, ""
}

// inside reports whether the file at p lies in the folder top. Folders are
// compared as files, so neither a link nor another case of a name hides it.
func inside(top, p string) bool {
	want, err := os.Stat(top)
	if err != nil {
		return true // cannot tell
	}
	for d := filepath.Dir(p); ; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil && os.SameFile(fi, want) {
			return true
		}
		if d == filepath.Dir(d) {
			return false
		}
	}
}

// askLB is what lb, run in the folder snapshot with env, answers about the
// files at paths, or why there is no answer.
func askLB(ctx context.Context, lb, snapshot string, env, paths []string) (data []byte, why string) {
	asked := paths[:min(len(paths), maxMemoryFiles)]
	call := func(budget int, more ...string) (answer []byte, said string, err error) {
		args := append([]string{"-C", snapshot, "context", "--budget", strconv.Itoa(budget)}, more...)
		// After "--", so that no file name is read as an option.
		return runLB(ctx, lb, snapshot, env, append(append(args, "--"), asked...))
	}
	refused := func(err error) bool {
		var exit *exec.ExitError
		return ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == lbRefusal
	}
	answer, said, err := call(memoryBudget)
	if refused(err) {
		// The exit code does not tell the two refusals apart: the report of
		// --json does, from a probe that ran to its end as the call did.
		report, _, probe := call(memoryBudget, "--json")
		var refusal struct {
			Error   string `json:"error"`
			Minimum int    `json:"minimum_budget"`
		}
		if refused(probe) && json.Unmarshal(report, &refusal) == nil {
			switch {
			case refusal.Minimum > maxMemoryBudget:
				return nil, fmt.Sprintf("the mandatory rules need %d tokens, more than the %d qm asks lb for", refusal.Minimum, maxMemoryBudget)
			case refusal.Minimum > memoryBudget:
				answer, said, err = call(refusal.Minimum)
			case strings.HasPrefix(refusal.Error, "no area matches"):
				return nil, nothingRecorded
			case refusal.Error != "":
				said = refusal.Error
			}
		}
	}
	switch {
	case errors.Is(err, errAnswerTooLarge):
		return nil, "lb context wrote more than " + size(maxMemory)
	case err != nil:
		said, _, _ = strings.Cut(strings.TrimSpace(said), "\n")
		return nil, fmt.Sprintf("lb context failed: %v: %s", err, said)
	}
	// With nothing recorded for the files, lb answers with its heading only.
	first, rest, _ := strings.Cut(strings.TrimSpace(string(answer)), "\n")
	if strings.TrimSpace(rest) == "" && (first == "" || strings.HasPrefix(first, "# ")) {
		return nil, nothingRecorded
	}
	if len(asked) < len(paths) {
		note := fmt.Sprintf("Note from qm: this memory was asked for the first %d of the %d changed files only.\n\n", len(asked), len(paths))
		answer = append([]byte(note), answer...)
	}
	return answer, ""
}

// errAnswerTooLarge is an output past its cap.
var errAnswerTooLarge = errors.New("the output is too large")

// runLB runs lb once in the folder dir: its output, and what it said on
// stderr.
func runLB(ctx context.Context, lb, dir string, env, args []string) (answer []byte, said string, err error) {
	cmd := exec.Command(lb, args...)
	cmd.Dir, cmd.Env = dir, env
	return bounded(ctx, cmd, maxMemory)
}

// bounded runs cmd, git or lb of the capture: its output up to max bytes and
// its stderr up to maxMemory. It runs in a process group of its own, which is
// ended when ctx is, and again when it has exited, so that no child of it
// stays. cmd must not watch a context of its own.
func bounded(ctx context.Context, cmd *exec.Cmd, max int) (answer []byte, said string, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	out := &capWriter{max: max, cancel: cancel}
	errOut := &capWriter{max: maxMemory, cancel: cancel}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// For a child that left the group and holds the output open.
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	end := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// Not exec.CommandContext, which stops watching ctx once cmd has exited.
	stop := context.AfterFunc(ctx, end)
	err = cmd.Wait()
	stop()
	end()
	if out.over || errOut.over {
		err = errAnswerTooLarge
	}
	return out.buf.Bytes(), errOut.buf.String(), err
}
