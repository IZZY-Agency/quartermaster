package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// startedEnv carries the folders of the first test process to the processes
// its tests start from the test binary: what a test set for itself is their
// environment from the start, and must not count as the user's.
const startedEnv = "QM_TEST_STARTED_FOLDERS"

// started is, in a test binary, the user's config and state folders: those
// the environment named before any test could change it, and those of the
// home folder. Outside tests it is empty.
var started = startedFolders()

func startedFolders() []string {
	if !testing.Testing() {
		return nil
	}
	if s := os.Getenv(startedEnv); s != "" {
		return filepath.SplitList(s)
	}
	var folders []string
	for _, d := range [][2]string{{"XDG_CONFIG_HOME", configFallback}, {"XDG_STATE_HOME", stateFallback}} {
		if f, err := resolve(d[0], d[1]); err == nil {
			folders = append(folders, f)
		}
		if home, err := os.UserHomeDir(); err == nil {
			folders = append(folders, filepath.Join(home, d[1], app))
		}
	}
	_ = os.Setenv(startedEnv, strings.Join(folders, string(filepath.ListSeparator)))
	return folders
}

// guard ends a test binary that resolved one of the user's own folders: the
// test would read the user's config or write into their state. It exits
// rather than panics or returns an error, since callers recover from the one
// and may drop the other. It does nothing outside tests.
func guard(env, folder string) {
	if !testing.Testing() || !slices.Contains(started, folder) {
		return
	}
	stack := make([]byte, 1<<20)
	stack = stack[:runtime.Stack(stack, true)]
	fmt.Fprintf(os.Stderr, "paths: a test resolved the user's own folder %s: set %s (or HOME) to a t.TempDir() in the test\n\n%s", folder, env, stack)
	os.Exit(2)
}
