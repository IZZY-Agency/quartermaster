package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
)

// The session qm records as its caller is the one the session file of the
// nearest claude above qm names, when nothing says otherwise. Anything less
// gives none.
func TestCallerSession(t *testing.T) {
	const (
		id    = "11111111-2222-4333-8444-555555555555"
		old   = "66666666-2222-4333-8444-555555555555"
		outer = "77777777-2222-4333-8444-555555555555"
	)
	// qm's parent 60 is a shell of claude 50, itself run by claude 40; 70 is
	// a shell with no claude above it.
	procs := []claudecode.Proc{
		{PID: 40, PPID: 1, Cmd: "claude"},
		{PID: 50, PPID: 40, Cmd: "claude --resume " + old},
		{PID: 60, PPID: 50, Cmd: "zsh"},
		{PID: 70, PPID: 1, Cmd: "zsh"},
	}
	for _, c := range []struct {
		name           string
		parent         int
		file           string // claude 50's session file, "" for none
		claudePID, env string
		unreadable     string // a session file that cannot be read
		copied         string // the session copy.json names for claude 50
		stale          string // the session of 50.json, of another start time
		want           string
	}{
		{name: "its parent chain", file: id, want: id},
		{name: "Claude Code's variables agree", file: id, claudePID: "50", env: id, want: id},
		{name: "after /clear the file and the variable name the new session", file: id, env: id, want: id},
		{name: "an inherited CLAUDE_PID of another claude", file: id, claudePID: "40"},
		{name: "an inherited CLAUDE_PID of no process", file: id, claudePID: "999"},
		{name: "no claude above qm", parent: 70, file: id, claudePID: "50"},
		{name: "a conflicting session variable", file: id, env: old},
		{name: "only the launch argument names it", env: old},
		{name: "only the launch argument, no variable"},
		{name: "not the form of a session id", file: "my-session"},
		{name: "its session file cannot be read", file: id, unreadable: "50"},
		{name: "only its own file is read", file: id, unreadable: "x", want: id},
		// A copy left beside it holds another session: it is no file of the
		// process, whatever pid it names.
		{name: "a leftover copy names another session", file: id, copied: old, want: id},
		{name: "only a leftover copy names one", copied: old},
		{name: "a file of an earlier process with this pid", stale: id},
		{name: "another claude's session file cannot be read", file: id, unreadable: "40", want: id},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newUpMachine(t)
			swapProcs(t, func() ([]claudecode.Proc, error) { return procs, nil })
			parent := 60
			if c.parent != 0 {
				parent = c.parent
			}
			swap(t, &qmParent, func() int { return parent })
			t.Setenv("CLAUDE_PID", c.claudePID)
			t.Setenv("CLAUDE_CODE_SESSION_ID", c.env)
			m.sessionFile(t, 40, outer)
			if c.file != "" {
				m.sessionFile(t, 50, c.file)
			}
			write := func(file, sid, more string) {
				put(t, filepath.Join(m.claude, "sessions", file), fmt.Sprintf(`{"pid":50,"sessionId":%q%s}`, sid, more))
			}
			if c.copied != "" {
				write("copy.json", c.copied, "")
			}
			if c.stale != "" {
				write("50.json", c.stale, `,"procStart":"Fri Nov 20 09:00:00 2026"`)
			}
			if c.unreadable != "" {
				p := filepath.Join(m.claude, "sessions", c.unreadable+".json")
				if err := os.RemoveAll(p); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(p, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if got := callerSession(); got != c.want {
				t.Errorf("callerSession() = %q, want %q", got, c.want)
			}
		})
	}
}
