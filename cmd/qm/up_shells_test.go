package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/hooks"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

const (
	ignoreShells = " AGTERM_CLAUDE_IGNORE_SHELLS=1 "
	// An inherited value is taken out of a coordinator that does not ask for it.
	unsetShells = " -u AGTERM_CLAUDE_IGNORE_SHELLS "
)

// qm up under agterm starts and resumes the coordinator with agterm told to
// leave background shells out of its status, unless the config says not to.
func TestUpCoordinatorIgnoresShells(t *testing.T) {
	for _, c := range []struct {
		name, config string
		restore      bool
		want         bool
	}{
		{"first run", `{}`, false, true},
		{"resume", `{}`, true, true},
		{"switched off, first run", `{"up":{"ignore_shells":false}}`, false, false},
		{"switched off, resume", `{"up":{"ignore_shells":false}}`, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, execd := hereMachine(t)
			writeConfig(t, c.config)
			if c.restore {
				m.project(t)
			}
			var out, errb bytes.Buffer
			if code := run([]string{"up", "--yes", "--here"}, &out, &errb); code != 0 {
				t.Fatalf("exit %d, stdout %q stderr %q", code, out.String(), errb.String())
			}
			if len(*execd) != 1 {
				t.Fatalf("exec'd %v, want the coordinator's script once", *execd)
			}
			b, err := os.ReadFile((*execd)[0])
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(b), ignoreShells); got != c.want {
				t.Errorf("script has %q = %v, want %v\n%s", ignoreShells, got, c.want, b)
			}
			if got := strings.Contains(string(b), unsetShells); got == c.want {
				t.Errorf("script has %q = %v, want %v\n%s", unsetShells, got, !c.want, b)
			}
		})
	}
}

// A coordinator qm up opens in a new tab asks for the variable, or has it
// taken out, the same way.
func TestUpNewTabCoordinatorShells(t *testing.T) {
	for _, c := range []struct {
		config string
		want   bool
	}{{`{}`, true}, {`{"up":{"ignore_shells":false}}`, false}} {
		t.Run(c.config, func(t *testing.T) {
			_, execd := hereMachine(t)
			writeConfig(t, c.config)
			var out, errb bytes.Buffer
			if code := run([]string{"up", "--yes"}, &out, &errb); code != 0 || len(*execd) != 0 {
				t.Fatalf("exit %d, exec'd %v, stdout %q stderr %q", code, *execd, out.String(), errb.String())
			}
			var scripts []string
			err := filepath.WalkDir(os.Getenv("XDG_STATE_HOME"), func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte("QM_PROJECT_ID=")) && bytes.HasPrefix(b, []byte("#!")) {
					scripts = append(scripts, string(b))
				}
				return nil
			})
			if err != nil || len(scripts) != 1 {
				t.Fatalf("coordinator scripts %q, %v", scripts, err)
			}
			has, unset := strings.Contains(scripts[0], ignoreShells), strings.Contains(scripts[0], unsetShells)
			if has != c.want || unset == c.want {
				t.Errorf("variable set %v, unset %v, want set %v\n%s", has, unset, c.want, scripts[0])
			}
		})
	}
}

// Only agterm reads the variable: no other launcher gets it.
func TestUpIgnoreShellsIsAgtermOnly(t *testing.T) {
	cfg := config.Defaults()
	for _, c := range []struct {
		name string
		l    launch.Launcher
		want bool
	}{
		{"agterm", launch.Agterm{}, true},
		{"tmux", launch.Tmux{}, false},
		{"none", nil, false},
	} {
		if got := upDeps(c.l, "", "", cfg).IgnoreShells; got != c.want {
			t.Errorf("%s: IgnoreShells = %v, want %v", c.name, got, c.want)
		}
	}
}

// --here starts the coordinator in this terminal, so that terminal decides,
// whatever launcher opens the workers' tabs: the one upHere takes it for,
// which with both variables set follows the launcher.
func TestUpHereFollowsTheCurrentTerminal(t *testing.T) {
	for _, c := range []struct {
		name            string
		tmux            bool // tmux is the launcher picked
		session, inPane string
		want            bool
	}{
		{"agterm tab, tmux launcher", true, "t-here", "", true},
		{"tmux pane, agterm launcher", false, "", "%1", false},
		{"both, tmux launcher", true, "t-here", "%1", false},
		{"both, agterm launcher", false, "t-here", "%1", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, execd := hereMachine(t)
			t.Setenv("AGTERM_SESSION_ID", c.session)
			env := upEnv
			swap(t, &upEnv, func(k string) string {
				if k == "TMUX_PANE" {
					return c.inPane
				}
				return env(k)
			})
			if c.tmux {
				swap(t, &upPick, func(string) (launch.Launcher, error) {
					return launch.Tmux{Bin: "tmux", Run: m.term.run}, nil
				})
			}
			var out, errb bytes.Buffer
			if code := run([]string{"up", "--yes", "--here"}, &out, &errb); code != 0 || len(*execd) != 1 {
				t.Fatalf("exit %d, exec'd %v, stdout %q stderr %q", code, *execd, out.String(), errb.String())
			}
			b, err := os.ReadFile((*execd)[0])
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(b), ignoreShells); got != c.want {
				t.Errorf("script has %q = %v, want %v\n%s", ignoreShells, got, c.want, b)
			}
			if got := strings.Contains(string(b), unsetShells); got == c.want {
				t.Errorf("script has %q = %v, want %v\n%s", unsetShells, got, !c.want, b)
			}
		})
	}
}

// The line's update is a command of qm's own that help does not list.
func TestRowLineCommandIsHidden(t *testing.T) {
	t.Setenv("AGTERM_SESSION_ID", "") // no tab: nothing is called
	var out, errb bytes.Buffer
	if code := run([]string{hooks.RowLineCommand, "x"}, &out, &errb); code != 0 || out.Len() != 0 || errb.Len() != 0 {
		t.Errorf("exit %d, stdout %q stderr %q", code, out.String(), errb.String())
	}
	if strings.Contains(usage(), hooks.RowLineCommand) {
		t.Errorf("usage lists it:\n%s", usage())
	}
}
