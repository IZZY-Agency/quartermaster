package paths

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// guardEnv says which folder TestGuardHelper resolves; guardHome, the home
// folder it sets for itself first.
const (
	guardEnv  = "QM_TEST_GUARD"
	guardHome = "QM_TEST_GUARD_HOME"
)

// TestGuardHelper is a test of a process of its own: it resolves a folder as
// a test that forgot to set its own does.
func TestGuardHelper(t *testing.T) {
	f := map[string]func() (string, error){"config": ConfigDir, "state": StateDir}[os.Getenv(guardEnv)]
	if f == nil {
		t.Skip("run by TestGuardEndsTheTestBinary")
	}
	if h := os.Getenv(guardHome); h != "" {
		t.Setenv("HOME", h)
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("XDG_STATE_HOME", "")
	}
	defer func() { _ = recover() }() // the hooks do: it must not hide the guard
	if _, err := f(); err != nil {
		t.Fatal(err)
	}
}

func TestGuardEndsTheTestBinary(t *testing.T) {
	home, xdg, own := t.TempDir(), t.TempDir(), t.TempDir()
	started := strings.Join([]string{
		filepath.Join(home, ".config", app), filepath.Join(home, ".local", "state", app),
	}, string(filepath.ListSeparator))
	for _, tc := range []struct {
		name  string
		env   []string
		ended bool
	}{
		{"the state folder of the home folder", []string{guardEnv + "=state"}, true},
		{"the config folder of the home folder", []string{guardEnv + "=config"}, true},
		{"the state folder XDG_STATE_HOME names", []string{guardEnv + "=state", "XDG_STATE_HOME=" + xdg}, true},
		{"the config folder XDG_CONFIG_HOME names", []string{guardEnv + "=config", "XDG_CONFIG_HOME=" + xdg}, true},
		{"the home folder's, with XDG_STATE_HOME taken away", []string{guardEnv + "=state", "XDG_STATE_HOME=" + xdg, guardHome + "=" + home}, true},
		{"a state folder the test set", []string{guardEnv + "=state", guardHome + "=" + own}, false},
		{"a config folder the test set", []string{guardEnv + "=config", guardHome + "=" + own}, false},
		// A test that runs its binary again gives it the folder it set.
		{"a state folder the parent test set", []string{guardEnv + "=state", "XDG_STATE_HOME=" + xdg, startedEnv + "=" + started}, false},
		{"the user's, in a process of a test", []string{guardEnv + "=state", startedEnv + "=" + started}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestGuardHelper$")
			cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME=", "XDG_STATE_HOME=", startedEnv+"=")
			cmd.Env = append(cmd.Env, tc.env...)
			out, err := cmd.CombinedOutput()
			if ended := err != nil; ended != tc.ended {
				t.Fatalf("ended = %v, want %v\n%s", ended, tc.ended, out)
			}
			if tc.ended && (!strings.Contains(string(out), "set XDG_") || !strings.Contains(string(out), "TestGuardHelper")) {
				t.Errorf("the output does not say what to set, or in which test:\n%s", out)
			}
		})
	}
}
