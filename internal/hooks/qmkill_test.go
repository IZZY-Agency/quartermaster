package hooks

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// killForms are the common shapes of a pattern kill, each around one target, @@.
var killForms = []string{
	`pkill "@@"`,
	`pkill -f "@@"`,
	`pkill -9 -f "@@"`,
	`pkill -TERM -f "@@"`,
	`pkill --signal TERM -f "@@"`,
	`killall "@@"`,
	`killall -9 "@@"`,
	`sudo pkill -f "@@"`,
	`timeout 5 pkill -f "@@"`,
	`make check; pkill -f "@@" || true`,
	`bash -c 'pkill -f "@@"'`,
	`eval 'pkill -f "@@"'`,
	"cat <<EOF\n$(pkill -f \"@@\")\nEOF",
	`kill $(pgrep -f "@@")`,
	"kill -9 `pgrep -f \"@@\"`",
	`kill $(pidof "@@")`,
	`pgrep -f "@@" | xargs kill`,
	`pgrep -f "@@" | head -1 | xargs -r kill -9`,
	`pgrep -f "@@" | while read p; do kill $p; done`,
	`for p in $(pgrep -f "@@"); do kill $p; done`,
	`p=$(pgrep -f "@@"); kill $p`,
	`xargs kill < <(pgrep -f "@@")`,
	`ps aux | grep "@@" | grep -v grep | awk '{print $2}' | xargs kill -9`,
	`kill $(ps aux | grep -i "@@" | awk '{print $2}')`,
	`ps -ef | awk "/@@/{print \$2}" | xargs kill`,
}

// killTargets are what the forms are aimed at: ours says the coordinator's
// rule refuses them.
var killTargets = []struct {
	name, target string
	ours         bool
}{
	{"qm", "qm", true},
	{"qm watch", "qm watch", true},
	{"claude", "claude", true},
	{"another name", "node", false},
	{"unreadable", "$NAME", false},
}

// qmKills are more commands that can end qm's processes or Claude sessions.
var qmKills = []string{
	`pkill -f 'qm watch'`,
	`pkill -f '[q]m watch'`,
	`pkill -f '[c]laude'`,
	`pkill -f 'q.*watch'`,
	`pkill -f watch`,
	`pkill -f 'spawn worker'`,
	`pkill -f 'spawn review'`,
	`pkill -f 'node|claude'`,
	`pkill -f 'claude --session-id'`,
	`pkill -f 'started by qm'`,
	`pkill -f 'questions rows'`,
	`pkill -f mcp-launch`,
	`pkill -f quartermaster/launch`,
	`pkill -f /opt/homebrew/bin/qm`,
	`pkill -f "$HOME/.local/bin/claude"`,
	`pkill -f "$(command -v qm) watch"`,
	`pkill -f "qm watch $NAME"`,
	`pkill $(echo claude)`,
	`pkill -x qm`,
	`pkill -xf 'qm watch'`,
	`pkill cla`,
	`pkill -i CLAUDE`,
	`pkill -fi 'QM Watch'`,
	`killall Claude`,
	`killall -m 'cl.*'`,
	`killall node claude`,
	`pkill -f .`,
	`pkill -f ''`,
	`pkill -f '.*'`,
	`pkill -u "$USER"`,
	`pkill -9 -u me`,
	`killall -u me`,
	`pkill -v node`,
	`killall -vm '[c]laude'`,
	`killall -qm 'cl.*'`,
	`killall -kill claude`,
	`killall -term qm`,
	`pkill -U501`,
	`pkill -9 -G20`,
	`pkill -usr1 claude`,
	`pkill -f claude-code`,
	`pkill -f qm-worker`,
	`/usr/bin/pkill -f 'qm watch'`,
	`env A=1 nohup pkill qm &`,
	`find . -name x -exec pkill qm ';'`,
	`tmux new-window 'pkill claude'`,
	`agtermctl session new --command 'pkill claude'`,
	`fish -c 'pkill claude'`,
	`echo 1 | xargs pkill claude`,
	`pkill -P $(pgrep claude)`,
	`kill $(pgrep node) $(pgrep claude)`,
	`kill $(ps -C claude -o pid=)`,
	`kill $(pgrep -u me)`,
	`sh -c 'kill $0' $(pgrep claude)`,
	`pgrep -fl qm | awk '{print $1}' | xargs kill`,
	`ps aux | grep -E 'node|claude' | awk '{print $2}' | xargs kill`,
	`ps aux | grep -e node -e claude | awk '{print $2}' | xargs kill`,
	`ps aux | grep '[q]m watch' | awk '{print $2}' | xargs kill`,
	`ps aux | grep -v grep | grep claude | awk '{print $2}' | xargs kill`,
	`ps aux | awk '/claude/ && !/grep/ {print $2}' | xargs kill`,
	`ps aux | awk '$0 ~ "claude" {print $2}' | xargs kill`,
	`ps aux | awk -v name=claude '$0 ~ name {print $2}' | xargs kill`,
	`mapfile -t ps < <(pgrep claude); kill "${ps[@]}"`,
	`pids=($(pgrep -f 'qm watch')); kill ${pids[@]}`,
	"git commit -m \"$(cat <<'EOF'\nit can't\nEOF\n)\"; pkill claude",
}

// notQMKills are commands the coordinator's rule lets through: other
// processes, searches, probes, kills by a pid and texts that only mention one.
var notQMKills = []string{
	`pkill node`,
	`pkill -f 'npm run dev'`,
	`pkill -f vite`,
	`pkill -f 'go test ./...'`,
	`pkill -f 'tsc --build'`,
	`pkill -f 'node server.js'`,
	`pkill -f 'php artisan serve'`,
	`pkill -f 'tsc --watch'`,
	`pkill -f 'tail -f'`,
	`pkill -f server`,
	`pkill -f mcp-server`,
	`pkill -f json`,
	`pkill -f .claude/worktrees/x/node_modules/.bin/vite`,
	`killall Finder`,
	`killall -9 node Finder`,
	`pkill qmail`,
	`pkill -f sqm-server`,
	`pkill -P 123`,
	`pkill -F server.pid`,
	`pkill -u me node`,
	`pkill -f "$DEV_SERVER"`,
	`pkill -f "$(cat name.txt)"`,
	`pkill "${NAME}"`,
	`echo x | xargs pkill`,
	`pkill -0 -f 'qm watch'`,
	`pkill --signal 0 claude`,
	`killall -0 claude`,
	`killall -s claude`,
	`killall -vs claude`,
	`pkill -P123`,
	`pkill -x claude-helper`,
	`killall claude-helper`,
	`killall -9 claude-tg qm-helper`,
	`kill $(pidof claude-helper)`,
	`sh -c 'kill -0 "$0"' "$(pgrep -n claude)"`,
	`pgrep claude | xargs sh -c 'kill -0 $0'`,
	`killall -d claude`,
	`killall -l`,
	`kill -0 $(pgrep claude)`,
	`kill -s 0 $(pgrep -f 'qm watch')`,
	`pgrep -fl 'qm watch'`,
	`pgrep claude | wc -l`,
	`ps aux | grep claude`,
	`ps aux | grep claude; kill 123`,
	`pgrep claude; pgrep node | xargs kill`,
	`ps aux | grep claude; ps aux | grep node | awk '{print $2}' | xargs kill`,
	`ps aux | grep node | grep -v claude | awk '{print $2}' | xargs kill`,
	`ps aux | grep -v 'qm watch' | grep node | awk '{print $2}' | xargs kill`,
	`ps aux | awk '/node/ && !/claude/ {print $2}' | xargs kill`,
	`ps aux | awk '$0 !~ /claude/ && /node/ {print $2}' | xargs kill`,
	`ps aux | grep node | awk '{gsub(/ +/," "); print $2}' | xargs kill`,
	`ps aux | grep node | awk '{gsub(/[^a-z]/,""); print $2}' | xargs kill`,
	`grep claude pids.txt | awk '{print $2}' | xargs kill`,
	`kill $(pgrep node)`,
	`kill $(pgrep -P 123)`,
	`kill 1234`,
	`kill $!`,
	`kill %1`,
	`kill $(cat ~/.local/state/quartermaster/watch.pid)`,
	`lsof -ti :3000 | xargs kill`,
	`qm watch`,
	`claude --version`,
	`git commit -m 'never pkill -f "qm watch"'`,
	`echo 'pkill claude'`,
	`grep -rn "pkill claude" .`,
	`ssh host pkill claude`,
	`docker exec c pkill claude`,
	`man pkill`,
	"cat <<'EOF' > notes\npkill claude\nEOF",
	"# pkill claude",
}

func TestQMKillForms(t *testing.T) {
	for _, form := range killForms {
		for _, target := range killTargets {
			cmd := strings.ReplaceAll(form, "@@", target.target)
			if got := qmKill(cmd); got != target.ours {
				t.Errorf("%s: refused = %v, want %v: %s", target.name, got, target.ours, cmd)
			}
		}
	}
}

func TestQMKillRefused(t *testing.T) {
	for _, cmd := range qmKills {
		if !qmKill(cmd) {
			t.Errorf("not refused: %s", cmd)
		}
	}
}

// TestQMKillAllows also takes the tables of the worker's rule: none of their
// commands is aimed at qm or Claude, but for those that search for "a", which
// is in "claude".
func TestQMKillAllows(t *testing.T) {
	others := slices.DeleteFunc(slices.Clone(patternKills), func(cmd string) bool { return strings.Contains(cmd, "pgrep a") })
	for _, cmd := range slices.Concat(notQMKills, otherCommands, ordinaryCommands, others) {
		if qmKill(cmd) {
			t.Errorf("refused: %s", cmd)
		}
	}
}

// TestQMKillLeavesPatternKill: the worker's rule stays stricter, a probe
// included.
func TestQMKillLeavesPatternKill(t *testing.T) {
	for _, cmd := range []string{`pkill node`, `pkill -0 claude`, `kill -0 $(pgrep claude)`, `kill $(pgrep node)`} {
		if !patternKill(cmd) {
			t.Errorf("the worker's rule lets through: %s", cmd)
		}
	}
}

// TestQMKillKillallSignal: -s sends nothing on macOS and names the signal
// elsewhere.
func TestQMKillKillallSignal(t *testing.T) {
	old := killallOS
	t.Cleanup(func() { killallOS = old })
	for _, c := range []struct {
		os, cmd string
		want    bool
	}{
		{"darwin", `killall -s TERM claude`, false},
		{"darwin", `killall -s claude`, false},
		{"linux", `killall -s TERM claude`, true},
		{"linux", `killall -sTERM claude`, true},
		{"linux", `killall -s 0 claude`, false},
		{"linux", `killall --signal KILL qm`, true},
	} {
		killallOS = c.os
		if got := qmKill(c.cmd); got != c.want {
			t.Errorf("%s: refused = %v, want %v: %s", c.os, got, c.want, c.cmd)
		}
	}
}

func TestQMKillCutInput(t *testing.T) {
	for _, list := range [][]string{qmKills, notQMKills} {
		for _, cmd := range list {
			for i := 0; i <= len(cmd); i++ {
				qmKill(cmd[:i])
			}
		}
	}
}

// killSession is one kind of session a kill can come from. refused says the
// coordinator's rule applies there.
type killSession struct {
	name    string
	setup   func(t *testing.T) map[string]any // the hook input's own fields
	refused bool
}

var killSessions = []killSession{
	{"the coordinator", func(t *testing.T) map[string]any {
		p := gateProject(t, nil)
		return map[string]any{"session_id": gateCoordinator, "cwd": p.Root}
	}, true},
	{"the coordinator after a clear", func(t *testing.T) map[string]any {
		p := gateProject(t, nil)
		t.Setenv("QM_SESSION_NAME", "shop-coord")
		return map[string]any{"session_id": "new-session", "cwd": p.Root}
	}, true},
	{"an adopted coordinator", func(t *testing.T) map[string]any {
		p := adoptedGate(t, nil)
		return map[string]any{"session_id": gateCoordinator, "cwd": p.Root}
	}, true},
	{"the coordinator's sub-agent", func(t *testing.T) map[string]any {
		p := gateProject(t, nil)
		return map[string]any{"session_id": gateCoordinator, "cwd": p.Root, "agent_id": "sub-1"}
	}, true},
	{"a side session of the project's folder", func(t *testing.T) map[string]any {
		p := adoptedGate(t, nil)
		t.Setenv("QM_SESSION_NAME", "shop-coord")
		return map[string]any{"session_id": "side-session", "cwd": p.Root}
	}, false},
	{"a session of no project", func(t *testing.T) map[string]any {
		return map[string]any{"session_id": gateCoordinator, "cwd": t.TempDir()}
	}, false},
	{"a worker", func(t *testing.T) map[string]any {
		p := gateProject(t, nil)
		t.Setenv("QM_ROLE", "worker")
		return map[string]any{"session_id": gateCoordinator, "cwd": p.Root}
	}, false},
}

func killInput(session map[string]any, cmd string) map[string]any {
	in := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": bash(cmd)}
	for k, v := range session {
		in[k] = v
	}
	return in
}

func TestQMKillSessions(t *testing.T) {
	for _, s := range killSessions {
		t.Run(s.name, func(t *testing.T) {
			cfg := setup(t)
			session := s.setup(t)
			for i, form := range []string{`pkill -f "@@"`, `killall "@@"`, `kill $(pgrep -f "@@")`, `ps aux | grep "@@" | awk '{print $2}' | xargs kill`} {
				for _, target := range killTargets {
					verdict := "pass"
					if s.refused && target.ours {
						verdict = "deny"
					}
					cmd := strings.ReplaceAll(form, "@@", target.target)
					t.Run(strconv.Itoa(i)+" "+target.name, func(t *testing.T) {
						want(t, fireInput(t, cfg, "qm-kill", killInput(session, cmd)), verdict)
					})
				}
			}
		})
	}
}

// TestQMKillRule: the rule refuses with one sentence on what to do instead,
// every time (it is never softened); note mode notes and off passes.
func TestQMKillRule(t *testing.T) {
	cfg := setup(t)
	session := killSessions[0].setup(t)
	kill := killInput(session, `pkill -f "qm watch"`)
	for range 2 * softenAfter {
		out := fireInput(t, cfg, "qm-kill", kill)
		want(t, out, "deny")
		for _, s := range []string{"TaskStop", "process id", "ends by itself"} {
			if !strings.Contains(string(out), s) {
				t.Errorf("reason lacks %q: %s", s, out)
			}
		}
	}
	if n := strings.Count(qmKillReason, ". "); n != 0 || !strings.HasSuffix(qmKillReason, ".") {
		t.Errorf("not one sentence: %s", qmKillReason)
	}
	want(t, fireInput(t, cfg, "qm-kill", killInput(session, "pkill node")), "pass")
	read := killInput(session, "pkill claude")
	read["tool_name"] = "Read"
	want(t, fireInput(t, cfg, "qm-kill", read), "pass")
	cfg.Rules = map[string]string{"qm-kill": "note"}
	want(t, fireInput(t, cfg, "qm-kill", kill), "note")
	cfg.Rules = map[string]string{"qm-kill": "off"}
	want(t, fireInput(t, cfg, "qm-kill", kill), "pass")
	if !slices.Contains(Names(), "qm-kill") {
		t.Error("qm status does not list qm-kill")
	}
}
