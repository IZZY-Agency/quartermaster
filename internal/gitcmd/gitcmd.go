// Package gitcmd starts git without the GIT_* variables of qm's environment:
// the one way qm runs git. An inherited variable (qm run from a git hook, or
// set by whoever started the session) must not decide which repository git
// answers for, how far it looks for one, which index it lists or which config
// it reads: qm's trust check, review sizing and LSP pick rest on that answer.
package gitcmd

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// Env is env without its GIT_* variables.
func Env(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
}

// Command is "git -C dir args..." in qm's environment without its GIT_*
// variables.
func Command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = Env(os.Environ())
	return cmd
}

// ReadOnlyEnv is Env for a git that writes nothing beside its answer: it takes
// no optional lock (git status would write the index), starts no filesystem
// monitor, fetches no object a partial clone lacks, but fails on it, and
// writes no trace the user's config asks for. The first fetch variable is git
// 2.45's; with no protocol allowed, the fetch of an older git fails too.
func ReadOnlyEnv(env []string) []string {
	return append(Env(env), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=",
		"GIT_TRACE2=0", "GIT_TRACE2_EVENT=0", "GIT_TRACE2_PERF=0",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.fsmonitor", "GIT_CONFIG_VALUE_0=false")
}

// ReadOnly is Command for a git that writes nothing beside its answer
// (ReadOnlyEnv).
func ReadOnly(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := Command(ctx, dir, args...)
	cmd.Env = ReadOnlyEnv(cmd.Env)
	return cmd
}
