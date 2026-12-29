package hooks

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/IZZY-Agency/quartermaster/internal/askgate"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
	qstore "github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/transcript"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// askGateReason is what the coordinator reads when a question is denied or a
// stop is blocked.
const askGateReason = askgate.Reason

// questionListReason is what the coordinator reads when a question asked in a
// turn the owner did not start is denied (a stop is blocked): it goes to the
// list, where it does not scroll away. A denial of it is found in the
// transcript by this text, so it names the turn's earlier denial.
const questionListReason = "This question would scroll away under the workers and tasks that write to you: file it with `qm ask FILE` (qm ask -h lists the fields) and carry on with what does not depend on its answer."

// askTranscriptTail is how much of the transcript's end the ask gate reads
// for the recent conversation.
const askTranscriptTail = 4 << 20

// askGate decides where a question to the user goes: an AskUserQuestion call,
// or a reply whose last line is a question. First it stops the coordinator
// from asking what it can decide itself (design 5.7): Jev judges the question
// over the recent conversation, both through the privacy gate first, and a
// question that is answerable from context, cheap to undo and not a product
// ruling is denied (a stop is blocked). A question Jev lets through, or that
// no one judges (Jev is off, the ask-gate switch is, or the judgment ends in
// an error or runs out of its budget, which is logged), is then denied once
// when the turn was started by something other than the owner: it goes to the
// question list (qm ask), which does not scroll away. The two decisions have
// their own switches: ask-gate and question-list.
func askGate(c *call) (result, error) {
	if c.in.AgentID != "" {
		return result{}, nil
	}
	var question string
	switch {
	case c.in.HookEventName == "PreToolUse" && c.in.ToolName == "AskUserQuestion":
		question = askedQuestions(c.in.ToolInput)
	case c.in.HookEventName == "Stop" && !c.in.StopHookActive:
		question = endingQuestion(c.in.LastAssistantMessage)
	}
	if strings.TrimSpace(question) == "" {
		return result{}, nil
	}
	// A question the owner set aside to discuss (#172) is brought to the
	// conversation at the owner's request: a reply or a call that names one
	// of this project's is let through by both rules.
	if namesDiscussion(c, question) {
		return result{}, nil
	}
	// advisory is a refusal of Jev that its switch (note) only says: the list,
	// when on, still decides.
	var advisory result
	if c.mode != "off" && c.ask != nil {
		deny, err := judgeQuestion(c, keepStart(question, policy.AskQuestionChars))
		if err != nil {
			// An error that is not the judge's is the transcript's, which
			// the list rule reads too: the caller logs it, once.
			if askgate.Stage(err) == "" {
				return result{}, err
			}
			// Nobody judged: the list rule below still decides. The
			// record is the one the caller writes for a rule's error.
			logRecord(c.in, "error", "ask-gate", "", err.Error())
		}
		if deny {
			advisory = result{deny: askGateReason, mode: c.mode, rule: "ask-gate"}
			if c.mode == "on" || c.also != "on" {
				return advisory, nil
			}
		}
	}
	if c.also == "off" || c.in.TranscriptPath == "" {
		return advisory, nil
	}
	listed, err := questionList(c)
	if err != nil {
		return result{}, err
	}
	if listed.deny != "" && (c.also == "on" || advisory.deny == "") {
		return listed, nil
	}
	return advisory, nil
}

// judgeQuestion asks Jev, through the privacy gate, whether the question
// should be denied.
func judgeQuestion(c *call, question string) (bool, error) {
	conv := ""
	if c.in.TranscriptPath != "" {
		var err error
		if conv, err = recentConversation(c.in.TranscriptPath); err != nil {
			return false, err
		}
	}
	// The reviewer-model rule's budget: what is left of the hook's deadline
	// but its reserve, so a gate or Jev that hangs still leaves the list rule
	// time to decide and answer.
	ctx, cancel := context.WithDeadline(context.Background(), c.end.Add(-hookReserve()))
	defer cancel()
	v, err := askgate.Judge(ctx, c.ask, c.gate, conv, question, nil)
	if err != nil {
		return false, err
	}
	return v.Deny(), nil
}

// questionList sends a question to the list when the turn it is asked in was
// started by something other than the owner: another session's message, a
// background task's notice. An origin the transcript does not tell is let
// through, and so are a question already filed (a stop whose reply names an id
// qm ask printed in this turn) and a call this gate already denied in this
// turn.
func questionList(c *call) (result, error) {
	turn, err := transcript.CurrentTurn(c.in.TranscriptPath, questionListReason)
	if err != nil {
		return result{}, err
	}
	if turn.Origin != transcript.OriginMachine {
		return result{}, nil
	}
	if c.in.HookEventName == "Stop" {
		for _, id := range turn.Filed {
			if namesID(c.in.LastAssistantMessage, id) {
				return result{}, nil
			}
		}
	} else if turn.Marked {
		return result{}, nil
	}
	// qm ask refuses outside a qm up project: the sentence would send the
	// coordinator to a command that fails.
	if ok, err := inProject(c.in.CWD); err != nil || !ok {
		return result{}, err
	}
	return result{deny: questionListReason, mode: c.also, rule: "question-list"}, nil
}

// inProject says whether qm ask finds a qm up project from cwd: the way
// qm up done does, QM_PROJECT_ID first, else the folder's project.
func inProject(cwd string) (bool, error) {
	if id := os.Getenv("QM_PROJECT_ID"); id != "" {
		_, ok, err := up.LoadID(id)
		return ok, err
	}
	if cwd == "" {
		return false, nil
	}
	_, ok, err := up.ProjectFor(cwd)
	return ok, err
}

// namesDiscussion says whether text names the id of a question of the
// session's project that is in discussion now. For a stop, the whole reply
// is read, not only its last line. Only the words of the text that are
// question ids are looked up (at most maxNamed), one file each, so a reply
// that names none reads nothing. A project or folder that cannot be read
// names none.
func namesDiscussion(c *call, text string) bool {
	if c.in.HookEventName == "Stop" {
		text = c.in.LastAssistantMessage
	}
	ids := namedIDs(text)
	if len(ids) == 0 {
		return false
	}
	project, err := projectIDFor(c.in.CWD)
	if err != nil || project == "" {
		return false
	}
	for _, id := range ids {
		if q, err := qstore.Load(project, id); err == nil && q.InDiscussion() {
			return true
		}
	}
	return false
}

// maxNamed caps the question ids a reply is checked for.
const maxNamed = 16

// idWord splits a text into words: an id is a word only when no letter,
// digit, underscore or dash touches it.
var idWord = regexp.MustCompile(`[^\p{L}\p{N}_-]+`)

// namedIDs is the distinct words of text that are question ids, in order,
// at most maxNamed.
func namedIDs(text string) []string {
	var ids []string
	for _, w := range idWord.Split(text, -1) {
		if qstore.ValidID(w) && !slices.Contains(ids, w) {
			ids = append(ids, w)
			if len(ids) == maxNamed {
				break
			}
		}
	}
	return ids
}

// namesID reports whether msg holds the question id as a word of its own:
// no letter, digit, underscore or dash touches it.
func namesID(msg, id string) bool {
	return slices.Contains(idWord.Split(msg, -1), id)
}

// askedQuestions is the text of an AskUserQuestion call: each question with
// its options.
func askedQuestions(input map[string]any) string {
	qs, _ := input["questions"].([]any)
	var b strings.Builder
	for _, q := range qs {
		m, _ := q.(map[string]any)
		text, _ := m["question"].(string)
		if text == "" {
			continue
		}
		b.WriteString(text)
		b.WriteString("\n")
		opts, _ := m["options"].([]any)
		for _, o := range opts {
			om, _ := o.(map[string]any)
			label, _ := om["label"].(string)
			desc, _ := om["description"].(string)
			if label == "" {
				continue
			}
			b.WriteString("- " + label)
			if desc != "" {
				b.WriteString(": " + desc)
			}
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// endingQuestion is the last non-empty line of msg when it ends with a
// question mark, else "".
func endingQuestion(msg string) string {
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if !strings.HasSuffix(last, "?") {
		return ""
	}
	return last
}

// recentConversation is the last policy.AskTurns user and assistant text
// turns of the main thread, oldest first, each as "role: text", at most
// policy.AskContextChars characters: older turns are dropped first, and a
// single turn over the cap keeps its end. Tool calls, tool results and
// thinking are not turns.
func recentConversation(path string) (string, error) {
	lines, err := transcript.TailLines(path, askTranscriptTail)
	if err != nil {
		return "", err
	}
	var turns []string
	size := 0
	for i := len(lines) - 1; i >= 0 && len(turns) < policy.AskTurns; i-- {
		role, text := turnText(lines[i])
		if text == "" {
			continue
		}
		t := role + ": " + text
		if size > 0 && size+len(t)+2 > policy.AskContextChars {
			break
		}
		t = keepEnd(t, policy.AskContextChars)
		turns = append(turns, t)
		size += len(t) + 2
	}
	for i, j := 0, len(turns)-1; i < j; i, j = i+1, j-1 {
		turns[i], turns[j] = turns[j], turns[i]
	}
	return strings.Join(turns, "\n\n"), nil
}

// keepStart is s cut to at most n bytes from its start, on a rune boundary.
func keepStart(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// keepEnd is s cut to at most n bytes from its end, on a rune boundary.
func keepEnd(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

// turnText reads one transcript line: the role and the text of a main-thread
// user or assistant message, or "" when the line is anything else.
func turnText(line []byte) (role, text string) {
	var e struct {
		Type        string `json:"type"`
		IsSidechain bool   `json:"isSidechain"`
		IsMeta      bool   `json:"isMeta"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil || e.IsSidechain || e.IsMeta || (e.Type != "user" && e.Type != "assistant") {
		return "", ""
	}
	var s string
	if json.Unmarshal(e.Message.Content, &s) == nil {
		return e.Type, strings.TrimSpace(s)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(e.Message.Content, &blocks) != nil {
		return "", ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, strings.TrimSpace(b.Text))
		}
	}
	return e.Type, strings.Join(parts, "\n")
}
