package hooks

import (
	"strings"
	"testing"
	"time"
)

// forcePushes can overwrite remote history.
var forcePushes = []string{
	"git push -f",
	"git push -f origin main",
	"git push origin main -f",
	"git push -qf",
	"git push -fu origin x",
	"git push -uf origin x",
	"git push -4f",
	"git push -fo ci.skip",
	"git push -o ci.skip -f",
	"git push -oci.skip -f",
	"git push -qo ci.skip --force",
	"git push --force",
	"git push --force origin main",
	"git push origin main --force",
	"git push --force-with-lease",
	"git push --force-with-lease=main",
	"git push --force-with-lease=main:abc123 origin main",
	"git push --force-if-includes",
	"git push --force-with-lease --force-if-includes",
	"git push --forc",
	"git push --force-w origin x",
	"git push --force-with",
	"git push --force-with=main",
	"git push --force-i",
	"git push --mirror",
	"git push --mirror backup",
	"git push --mir backup",
	"git push --m backup",
	"git push origin +main",
	"git push origin +HEAD:main",
	"git push origin main +dev",
	"git push origin '+refs/heads/*:refs/heads/*'",
	"git push origin \"+$branch\"",
	"git push origin +:",
	"git push -- origin +main",
	"git push --end-of-options origin +main",
	"git push -- +main",
	"git push --repo origin -f",
	"git push --repo=origin +main",
	"git push --signed -f",
	"git push --force-with-lease origin",
	"git push --recurse-submodules check -f",
	"git push --push-option ci.skip -f",

	"/usr/bin/git push -f",
	"~/bin/git push -f",
	"$HOME/bin/git push -f",
	"\\git push -f",
	"\"git\" push '-f'",
	"git 'push' --force",
	"git-push -f",
	"git -C /tmp/x push -f",
	"git -C \"$dir\" push -f",
	"git -C $(git rev-parse --show-toplevel) push -f",
	"git -c push.default=current push -f",
	"git -c a.b=1 -c c.d=2 -C x push --force",
	"git --git-dir=/x/.git push -f",
	"git --git-dir /x/.git push -f",
	"git --work-tree /x push -f",
	"git --work-tree=/x --git-dir=/x/.git push -f",
	"git --namespace n push -f",
	"git --config-env a.b=HOME push -f",
	"git --attr-source HEAD push -f",
	"git --shallow-file x push -f",
	"git --no-pager push -f",
	"git -P --no-optional-locks --literal-pathspecs push -f",
	"git -p --bare --no-replace-objects --no-advice --no-lazy-fetch push -f",
	"git --exec-path=/x push -f",

	"env A=1 git push -f",
	"env -i git push -f",
	"A=1 git push -f",
	"GIT_SSH_COMMAND='ssh -i k' git push -f",
	"command git push -f",
	"exec git push -f",
	"nohup git push -f &",
	"time git push -f",
	"timeout 60 git push -f",
	"nice -n 5 git push -f",
	"sudo -u me git push -f",
	"xargs git push -f",
	"echo origin | xargs -I{} git push -f {}",
	"rtk git push -f",
	"rtk git -C x push -f",
	"rtk -v git push --force",
	"rtk -vv --skip-env git push -f",
	"/opt/homebrew/bin/rtk git push -f",
	"rtk proxy git push -f",
	"rtk proxy -- git push -f",
	"rtk proxy --skip-env git push -f",
	"rtk -v proxy /usr/bin/git push -qf",
	"rtk proxy 'git push -f'",
	"rtk proxy env A=1 git push -f",
	"rtk proxy sh -c 'git push -f'",
	"rtk bypass git push -f",
	"rtk run git push -f",
	"rtk run -c 'git push -f'",
	"rtk run --command='git push -f'",
	"rtk run --shell bash -c 'git push -f'",
	"rtk err git push -f",
	"rtk summary 'git push -f'",
	"rtk test --shell=bash 'git push -f'",
	"env A=1 rtk proxy rtk git push -f",

	"git add . && git push -f",
	"git commit -m x; git push --force",
	"make check || git push -f",
	"git push -f 2>&1 | tail -5",
	"git push 2>/dev/null -f",
	"git push &>/dev/null -f",
	"git push &>>push.log --force",
	"git push > >(cat) -f",
	"git push origin 2> >(tee push.log) +main",
	"git push -q > >(sed 's/)/]/' >log) -f",
	"bash -c 'git push &>/dev/null -f'",
	"echo > >(git push -f)",
	"git push \\\n  -f",
	"if true; then git push -f; fi",
	"for r in a b; do git push -f $r; done",
	"( git push -f )",
	"{ git push -f; }",
	"f() { git push -f; }; f",
	"! git push -f",
	"case $x in a) git push -f ;; esac",
	"echo $(git push -f)",
	"echo `git push -f`",
	"echo \"$(git push -f)\"",
	"out=$(git push -f 2>&1)",
	"cat <(git push -f)",
	"cat <<EOF\n$(git push -f)\nEOF",
	"bash -c 'git push -f'",
	"sh -lc \"cd /tmp && git push -f\"",
	"zsh -c 'git -C x push origin +main'",
	"fish -c 'git push -f'",
	"fish --command='git push -f'",
	"eval 'git push -f'",
	"eval git push -f",
	"find . -name .git -execdir git push -f ';'",
	"find . -name x -exec sh -c 'git push -f' ';'",
	"tmux new-window 'git push -f'",
	"tmux send-keys -t a 'git push -f' Enter",
	"agtermctl session new --command 'git push -f'",
	"git commit -m \"$(cat <<'EOF'\nit can't\nEOF\n)\" && git push -f",
}

// plainCommands do not force a push.
var plainCommands = []string{
	"",
	"git",
	"git push",
	"git push origin main",
	"git push -u origin x",
	"git push --set-upstream origin x",
	"git push -q",
	"git push -nqv origin x",
	"git push --delete origin x",
	"git push -d origin x",
	"git push origin :x",
	"git push origin :refs/tags/v1",
	"git push --tags",
	"git push --follow-tags",
	"git push --fol",
	"git push --all",
	"git push --prune origin",
	"git push --porcelain --progress",
	"git push --atomic --no-verify",
	"git push --no-force",
	"git push --no-force-with-lease",
	"git push --no-force-if-includes",
	"git push --no-mirror",
	"git push --signed=if-asked",
	"git push origin main:main",
	"git push origin HEAD",
	"git push origin feature/a+b",
	"git push origin v1.0.0+build",
	"git push -o ci.skip",
	"git push -oforce",
	"git push -o -f",
	"git push -qo -f",
	"git push -ofoo=+bar",
	"git push --push-option=--force",
	"git push --push-option --force",
	"git push --push-o -f",
	"git push -o +x origin main",
	"git push --receive-pack 'git-receive-pack -f' origin",
	"git push --exec=--force origin",
	"git push -- -f",
	"git push origin main -- --force",
	"git push --end-of-options -f",
	"git push origin main 2>&1 | tail -f log",
	"git push && rm -f x",
	"git push &>/dev/null; rm -f x",
	"git push &>log && git checkout -f main",
	"git push > >(grep -f patterns)",
	"git push 2> >(tail -f) origin x",
	"diff <(git show a:x) <(git show -f b:x)",
	"git --version push -f",
	"git -v push -f",
	"git --help push -f",
	"git -h push -f",
	"git --exec-path push -f",
	"git --html-path push -f",
	"git --man-path push -f",
	"git --info-path push -f",
	"git push; git checkout -f main",
	"git checkout -f main",
	"git switch -f main",
	"git clean -fdx",
	"git fetch --force",
	"git pull -f",
	"git pull --force origin main",
	"git branch -f x HEAD",
	"git tag -f v1",
	"git add -f x",
	"git merge origin/main",
	"git -c push.default=current checkout -f",
	"git -C push checkout -f",
	"git -c alias.push=x status -f",
	"git stash push -m x",
	"git stash push -m '+x' -- +f",
	"git subtree push --prefix=x origin main",
	"git help push",
	"git log --grep push -f",
	"git remote add push +x",
	"rm -f push",
	"docker push -f x",
	"npm publish --force",
	"make push FORCE=-f",
	"gh pr merge --squash",
	"rtk git push",
	"rtk git checkout -f",
	"rtk proxy git push",
	"rtk proxy grep -rn 'git push -f' .",
	"rtk grep 'git push -f' README.md",
	"rtk run -c 'git push'",
	"rtk gain",
	"rtk",
	"echo git push -f",
	"echo 'git push --force'",
	"printf '%s\\n' \"git push -f\"",
	"git commit -m 'never git push -f'",
	"git commit -m \"git push --force is refused; push +main too\"",
	"git commit -m \"$(cat <<'EOF'\nNever run `git push -f` here, it can't be undone\nEOF\n)\"",
	"git commit -m \"$(cat <<-\"EOF\"\n\tcan't (run `git push -f`\n\tEOF\n)\" && git push",
	"gh pr create --body 'do not git push -f'",
	"grep -rn 'git push --force' .",
	"cat <<'EOF'\n$(git push -f)\nEOF",
	"cat <<EOF > notes\ngit push -f\nEOF",
	"# git push -f",
	"git push # -f",
	"command -v git push -f",
	"sudo -l git push -f",
	"args=(git push -f); echo ${#args[@]}",
	"flags=(-f push)",
	"for w in git push -f; do echo $w; done",
	"ssh host git push -f",
}

func TestForcePushRefused(t *testing.T) {
	for _, cmd := range forcePushes {
		if !forcePush(cmd) {
			t.Errorf("not refused: %q", cmd)
		}
	}
}

func TestForcePushAllowsOtherCommands(t *testing.T) {
	for _, list := range [][]string{plainCommands, ordinaryCommands, otherCommands, patternKills} {
		for _, cmd := range list {
			if forcePush(cmd) {
				t.Errorf("refused: %q", cmd)
			}
		}
	}
}

// TestForcePushLongRunnerChain: the work grows with the command's length, not
// its square, so a long chain of runners is judged within the hook's time.
func TestForcePushLongRunnerChain(t *testing.T) {
	cmd := strings.Repeat("rtk proxy ", 100000) + "git push -f"
	done := make(chan bool, 1)
	go func() { done <- forcePush(cmd) }()
	select {
	case refused := <-done:
		if !refused {
			t.Error("not refused")
		}
	case <-time.After(hookTimeout):
		t.Fatal("not judged within the hook's time")
	}
}

// TestForcePushCutInput: every prefix of every table command is read without
// a panic.
func TestForcePushCutInput(t *testing.T) {
	extra := []string{"git push -o", "git push --repo", "git -C", "git -c", "git push -", "git push --", "git push --=x", "git push +", "git push &>", "git push > >(", "git push <(", "rtk -v", "rtk run -c", "rtk run --command", "rtk proxy --shell", "rtk proxy --", "git-push", "| |", "$(", "<("}
	for _, list := range [][]string{forcePushes, plainCommands, wrappedLaunches, extra} {
		for _, cmd := range list {
			for i := 0; i <= len(cmd); i++ {
				forcePush(cmd[:i])
			}
		}
	}
}

// TestForcePushRule: the rule refuses with what to do instead, every time (it
// is never softened to a note), in subagents too; note mode notes and off
// passes.
func TestForcePushRule(t *testing.T) {
	cfg := setup(t)
	for range 2 * softenAfter {
		out := fire(t, cfg, "force-push", "Bash", bash("git push -qf"))
		want(t, out, "deny")
		for _, s := range []string{"merge the base branch", "push normally", "coordinator"} {
			if !strings.Contains(string(out), s) {
				t.Errorf("reason lacks %q: %s", s, out)
			}
		}
	}
	want(t, fireInput(t, cfg, "force-push", map[string]any{
		"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": bash("git push -qf"),
		"agent_id": "a1", "agent_type": "general-purpose",
	}), "deny")
	want(t, fire(t, cfg, "force-push", "Bash", bash("git push")), "pass")
	want(t, fire(t, cfg, "force-push", "Read", map[string]any{"file_path": "/x", "command": "git push -f"}), "pass")
	cfg.Rules = map[string]string{"force-push": "note"}
	want(t, fire(t, cfg, "force-push", "Bash", bash("git push -f")), "note")
	cfg.Rules = map[string]string{"force-push": "off"}
	want(t, fire(t, cfg, "force-push", "Bash", bash("git push -f")), "pass")
}
