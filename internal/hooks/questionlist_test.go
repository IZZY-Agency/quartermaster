package hooks

import (
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
)

// listSetup is setup inside a qm up project, where qm ask works.
func listSetup(t *testing.T) config.Config {
	t.Helper()
	cfg := setup(t)
	gateProject(t, nil)
	return cfg
}

// listCall is an AskUserQuestion call or a stop over the transcript fixture
// testdata/turn-NAME.jsonl.
func listCall(event, name, msg string) map[string]any {
	path := "testdata/turn-" + name + ".jsonl"
	if event == "tool" {
		in := askCall("Which price tier?")
		in["transcript_path"] = path
		return in
	}
	in := stopCall(msg, false)
	in["transcript_path"] = path
	return in
}

const listQuestion = "Which price tier should the export use?"

// jevState is how Jev answers: it refuses the question, lets it through, or is
// off (no TypeSafe key).
type jevState string

const (
	jevRefuses jevState = "refuses"
	jevPasses  jevState = "passes"
	jevOff     jevState = "off"
)

func useJevState(t *testing.T, s jevState) {
	t.Helper()
	switch s {
	case jevRefuses:
		useJev(t, askJev(0.9, 0.9, 0.1), &fakeGate{})
	case jevPasses:
		useJev(t, askJev(0.9, 0.9, 0.8), &fakeGate{})
	default:
		useJev(t, nil, nil)
	}
}

// TestQuestionListTable: each origin of the turn times each event, with Jev
// refusing, passing and off. Jev decides first; then a question in a turn
// something other than the owner started goes to the list. An origin that
// cannot be told lets the question through.
func TestQuestionListTable(t *testing.T) {
	origins := []struct {
		name string
		list bool // the question goes to the list
	}{
		{"owner", false},
		{"peer", true},
		{"task", true},
		{"system", true},
		{"unreadable", false},
	}
	for _, o := range origins {
		for _, event := range []string{"tool", "stop"} {
			for _, j := range []jevState{jevRefuses, jevPasses, jevOff} {
				t.Run(o.name+"/"+event+"/"+string(j), func(t *testing.T) {
					cfg := listSetup(t)
					useJevState(t, j)
					out := fireInput(t, cfg, "ask-gate", listCall(event, o.name, listQuestion))
					wantReason := ""
					switch {
					case j == jevRefuses:
						wantReason = askGateReason
					case o.list:
						wantReason = questionListReason
					}
					assertReason(t, event, out, wantReason)
				})
			}
		}
	}
}

// assertReason checks the hook's output: no output when want is empty, else a
// deny (a tool call) or a block (a stop) with want as the reason.
func assertReason(t *testing.T, event string, out []byte, want string) {
	t.Helper()
	if want == "" {
		if len(out) != 0 {
			t.Errorf("got %s, want pass", out)
		}
		return
	}
	if len(out) == 0 {
		t.Fatalf("passed, want %q", want)
	}
	if event == "tool" {
		if got := decode(t, out).HookSpecificOutput["permissionDecisionReason"]; got != want {
			t.Errorf("reason %v (%s), want %q", got, out, want)
		}
		return
	}
	if o := decode(t, out); o.Decision != "block" || o.Reason != want {
		t.Errorf("got %s, want a block with %q", out, want)
	}
}

func TestQuestionListReasonIsOneSentence(t *testing.T) {
	if strings.Count(questionListReason, ".") != 1 || !strings.HasSuffix(questionListReason, ".") || !strings.Contains(questionListReason, "qm ask FILE") {
		t.Errorf("reason %q: want one sentence naming qm ask FILE", questionListReason)
	}
}

// TestQuestionListSwitch: the rule has its own switch, and the ask gate's
// switch does not turn it off.
func TestQuestionListSwitch(t *testing.T) {
	set := func(ask, list string) config.Config {
		cfg := listSetup(t)
		cfg.Rules["ask-gate"] = ask
		cfg.Rules["question-list"] = list
		return cfg
	}
	t.Run("off", func(t *testing.T) {
		cfg := set("on", "off")
		useJevState(t, jevPasses)
		for _, event := range []string{"tool", "stop"} {
			assertReason(t, event, fireInput(t, cfg, "ask-gate", listCall(event, "peer", listQuestion)), "")
		}
	})
	t.Run("off keeps the ask gate", func(t *testing.T) {
		cfg := set("on", "off")
		useJevState(t, jevRefuses)
		assertReason(t, "tool", fireInput(t, cfg, "ask-gate", listCall("tool", "peer", listQuestion)), askGateReason)
	})
	t.Run("ask gate off keeps the list", func(t *testing.T) {
		cfg := set("off", "on")
		ask := askJev(0.9, 0.9, 0.1)
		useJev(t, ask, &fakeGate{})
		for _, event := range []string{"tool", "stop"} {
			assertReason(t, event, fireInput(t, cfg, "ask-gate", listCall(event, "peer", listQuestion)), questionListReason)
		}
		if ask.calls.Load() != 0 {
			t.Errorf("Jev asked %d times with the ask gate off", ask.calls.Load())
		}
	})
	t.Run("both off", func(t *testing.T) {
		cfg := set("off", "off")
		useJevState(t, jevRefuses)
		for _, event := range []string{"tool", "stop"} {
			assertReason(t, event, fireInput(t, cfg, "ask-gate", listCall(event, "peer", listQuestion)), "")
		}
	})
	t.Run("note", func(t *testing.T) {
		cfg := set("on", "note")
		useJevState(t, jevPasses)
		out := fireInput(t, cfg, "ask-gate", listCall("tool", "peer", listQuestion))
		want(t, out, "note")
		if got := decode(t, out).HookSpecificOutput["additionalContext"]; got != questionListReason {
			t.Errorf("note %v, want the sentence", got)
		}
		// A stop is let through, and only logged.
		if out := fireInput(t, cfg, "ask-gate", listCall("stop", "peer", listQuestion)); len(out) != 0 {
			t.Errorf("stop: got %s, want no output", out)
		}
		recs := records(t, "guard")
		if len(recs) != 1 || recs[0].Rule != "question-list" || recs[0].Action != "stop-allowed" {
			t.Errorf("guard records %+v, want one question-list stop-allowed", recs)
		}
	})
	t.Run("ask gate note with Jev refusing, list on", func(t *testing.T) {
		// The advisory refusal does not switch the enforcing rule off.
		cfg := set("note", "on")
		useJevState(t, jevRefuses)
		for _, event := range []string{"tool", "stop"} {
			assertReason(t, event, fireInput(t, cfg, "ask-gate", listCall(event, "peer", listQuestion)), questionListReason)
		}
		// On an owner's turn only the advisory refusal remains: a note, and a
		// stop let through.
		want(t, fireInput(t, cfg, "ask-gate", listCall("tool", "owner", listQuestion)), "note")
		if out := fireInput(t, cfg, "ask-gate", listCall("stop", "owner", listQuestion)); len(out) != 0 {
			t.Errorf("stop: got %s, want no output", out)
		}
		recs := records(t, "guard")
		if len(recs) != 1 || recs[0].Rule != "ask-gate" || recs[0].Action != "stop-allowed" {
			t.Errorf("guard records %+v, want one ask-gate stop-allowed", recs)
		}
	})
	t.Run("both note, Jev refusing", func(t *testing.T) {
		// The first decision's note is the one said.
		cfg := set("note", "note")
		useJevState(t, jevRefuses)
		out := fireInput(t, cfg, "ask-gate", listCall("tool", "peer", listQuestion))
		if got := decode(t, out).HookSpecificOutput["additionalContext"]; got != askGateReason {
			t.Errorf("note %v, want the ask gate's", got)
		}
	})
	t.Run("ask gate note, list on", func(t *testing.T) {
		// Jev's refusal is only a note; the list is on and decides on its own
		// turn: a question Jev lets through goes to the list.
		cfg := set("note", "on")
		useJevState(t, jevPasses)
		assertReason(t, "tool", fireInput(t, cfg, "ask-gate", listCall("tool", "peer", listQuestion)), questionListReason)
	})
	t.Run("listed in the rule names", func(t *testing.T) {
		found := false
		for _, n := range Names() {
			found = found || n == "question-list"
		}
		if !found {
			t.Errorf("Names() = %v lacks question-list", Names())
		}
	})
}

// TestQuestionListOnceAndFiled: a question already filed is not asked again, a
// denied call is denied once per turn, a stop that is let through stays so,
// and a sub-agent is never gated.
func TestQuestionListOnceAndFiled(t *testing.T) {
	t.Run("denied once per turn", func(t *testing.T) {
		cfg := listSetup(t)
		useJevState(t, jevPasses)
		assertReason(t, "tool", fireInput(t, cfg, "ask-gate", listCall("tool", "denied", listQuestion)), "")
		// The next turn is denied again.
		assertReason(t, "tool", fireInput(t, cfg, "ask-gate", listCall("tool", "peer", listQuestion)), questionListReason)
	})
	t.Run("a stop after the filing passes when the reply names the id", func(t *testing.T) {
		cfg := listSetup(t)
		useJevState(t, jevPasses)
		for _, msg := range []string{
			"Filed question 0abc123. Which retry count?",
			"Which retry count? (question 0abc123)",
			"I filed the retry question as 0abc123 in the list; should the workers go on?",
		} {
			assertReason(t, "stop", fireInput(t, cfg, "ask-gate", listCall("stop", "filed", msg)), "")
		}
	})
	t.Run("another id does not pass", func(t *testing.T) {
		cfg := listSetup(t)
		useJevState(t, jevPasses)
		for _, msg := range []string{"Which retry count (question 0abc12)?", "Which retry count (question 0abc1234)?", "Which retry count (question 0abc123-2)?", "Which retry count?"} {
			assertReason(t, "stop", fireInput(t, cfg, "ask-gate", listCall("stop", "filed", msg)), questionListReason)
		}
	})
	t.Run("an id filed in another turn does not pass", func(t *testing.T) {
		cfg := listSetup(t)
		useJevState(t, jevPasses)
		assertReason(t, "stop", fireInput(t, cfg, "ask-gate", listCall("stop", "peer", "See question 0abc123. Which retry count?")), questionListReason)
	})
	t.Run("stop_hook_active", func(t *testing.T) {
		cfg := listSetup(t)
		ask := askJev(0.9, 0.9, 0.1)
		useJev(t, ask, &fakeGate{})
		in := listCall("stop", "peer", listQuestion)
		in["stop_hook_active"] = true
		assertReason(t, "stop", fireInput(t, cfg, "ask-gate", in), "")
	})
	t.Run("sub-agent", func(t *testing.T) {
		cfg := listSetup(t)
		useJevState(t, jevPasses)
		for _, event := range []string{"tool", "stop"} {
			in := listCall(event, "peer", listQuestion)
			in["agent_id"] = "sub-1"
			assertReason(t, event, fireInput(t, cfg, "ask-gate", in), "")
		}
	})
	t.Run("a session qm started", func(t *testing.T) {
		cfg := listSetup(t)
		t.Setenv("QM_ROLE", "worker")
		useJevState(t, jevPasses)
		assertReason(t, "tool", fireInput(t, cfg, "ask-gate", listCall("tool", "peer", listQuestion)), "")
	})
	t.Run("not a question", func(t *testing.T) {
		cfg := listSetup(t)
		useJevState(t, jevPasses)
		assertReason(t, "stop", fireInput(t, cfg, "ask-gate", listCall("stop", "peer", "Done.")), "")
	})
	t.Run("outside a qm up project", func(t *testing.T) {
		// qm ask refuses there: the sentence would send the coordinator to a
		// command that fails.
		cfg := setup(t)
		useJevState(t, jevPasses)
		for _, event := range []string{"tool", "stop"} {
			assertReason(t, event, fireInput(t, cfg, "ask-gate", listCall(event, "peer", listQuestion)), "")
		}
		t.Setenv("QM_PROJECT_ID", "gone")
		assertReason(t, "tool", fireInput(t, cfg, "ask-gate", listCall("tool", "peer", listQuestion)), "")
	})
	t.Run("no transcript", func(t *testing.T) {
		cfg := listSetup(t)
		useJevState(t, jevPasses)
		in := listCall("tool", "peer", listQuestion)
		delete(in, "transcript_path")
		assertReason(t, "tool", fireInput(t, cfg, "ask-gate", in), "")
		if recs := records(t, "error"); len(recs) != 0 {
			t.Errorf("error records %v, want none", recs)
		}
	})
}

// TestQuestionListLetsThroughOnATranscriptError: a transcript that cannot be
// read never traps the coordinator.
func TestQuestionListLetsThroughOnATranscriptError(t *testing.T) {
	cfg := listSetup(t)
	useJevState(t, jevOff)
	in := listCall("tool", "peer", listQuestion)
	in["transcript_path"] = "testdata/none.jsonl"
	assertReason(t, "tool", fireInput(t, cfg, "ask-gate", in), "")
}
