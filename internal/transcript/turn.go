package transcript

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Origin tells who started a turn.
type Origin string

const (
	// OriginUnknown: the transcript does not say, or the start of the turn is
	// out of reach. A caller treats it as the owner's: nothing is blocked on
	// a guess.
	OriginUnknown Origin = ""
	// OriginOwner: the owner wrote the message the turn answers.
	OriginOwner Origin = "owner"
	// OriginMachine: another session's message, a background task's notice or
	// any other message the owner did not write.
	OriginMachine Origin = "machine"
)

// Turn is what the end of a transcript says about the turn in progress.
type Turn struct {
	// Origin is who started the turn, Kind how the transcript names it:
	// "human", "peer", "task-notification", "system", or the name Claude Code
	// gives another origin. Both are empty when Origin is OriginUnknown.
	Origin Origin
	Kind   string
	// Filed are the question ids a qm ask run by a Bash call of this turn
	// printed, oldest first; a failed run or any other command's output is not
	// a filing.
	Filed []string
	// Marked says an AskUserQuestion call of this turn was denied with the
	// marker CurrentTurn was given: the text of a denial the gate gave
	// earlier in the turn.
	Marked bool
}

// filedLine is what qm ask prints once a question is filed; qmAsk is a Bash
// command that runs it.
var (
	filedLine = regexp.MustCompile(`\bfiled question ([a-z0-9][a-z0-9-]{0,31}):`)
	qmAsk     = regexp.MustCompile(`\bqm\s+ask\b`)
)

// CurrentTurn reads the end of the transcript at path back to the message
// that started the turn in progress: the last main-thread user entry that is
// not a tool result, a meta line, a companion of another entry or a
// compaction summary (a message the owner types while the turn runs counts
// too). Origin is told from the entry's origin, else its turnOrigin; an entry
// from an older Claude Code, which has neither, from the markers of the
// notices Claude Code writes as user text (anything else is the owner's
// typing). The origin is OriginUnknown whenever it cannot be told: a start
// out of reach, behind a compaction boundary or an unreadable last line, or an
// origin Claude Code calls unknown. Lines that cannot be read are skipped and
// sub-agent lines are never read.
func CurrentTurn(path, marker string) (Turn, error) {
	return currentTurn(path, marker, factsTail)
}

func currentTurn(path, marker string, tail int64) (Turn, error) {
	lines, skippedLast, err := tailLines(path, tail)
	if err != nil || skippedLast {
		// The newest line is unread: it may be the owner's message.
		return Turn{}, err
	}
	uses := map[string]toolUse{}
	var results []toolResult // newest first
	var t Turn
	finish := func(o Origin, kind string) Turn {
		t.Origin, t.Kind = o, kind
		for i := len(results) - 1; i >= 0; i-- {
			r := results[i]
			u, ok := uses[r.id]
			switch {
			case !ok:
			case u.name == "Bash" && qmAsk.MatchString(u.command) && !r.isError:
				for _, m := range filedLine.FindAllStringSubmatch(r.text, -1) {
					t.Filed = append(t.Filed, m[1])
				}
			case u.name == "AskUserQuestion" && r.isError && marker != "" && strings.Contains(r.text, marker):
				t.Marked = true
			}
		}
		return t
	}
	for i := len(lines) - 1; i >= 0; i-- {
		var e turnEntry
		if json.Unmarshal(lines[i], &e) != nil || e.IsSidechain {
			continue
		}
		switch e.Type {
		case "system":
			if e.Subtype == "compact_boundary" {
				return finish(OriginUnknown, ""), nil
			}
		case "assistant":
			for _, u := range e.toolUses() {
				uses[u.id] = u
			}
		case "attachment":
			// A message typed while the turn runs reaches it as a queued
			// command; a notice that arrives that way does not start a turn.
			if e.Attachment.Type == "queued_command" && e.Attachment.Origin.Kind == "human" {
				return finish(OriginOwner, "human"), nil
			}
		case "user":
			if e.TurnCompanion {
				continue
			}
			text, rs := e.parts()
			if len(rs) > 0 {
				results = append(results, rs...)
				continue
			}
			if e.IsCompactSummary {
				return finish(OriginUnknown, ""), nil // the turn's start was compacted away
			}
			origin, kind, skip := e.origin(text)
			if skip {
				continue // a meta line: the turn started before it
			}
			return finish(origin, kind), nil
		}
	}
	return finish(OriginUnknown, ""), nil
}

// turnEntry is the part of a transcript line CurrentTurn reads.
type turnEntry struct {
	Type             string `json:"type"`
	Subtype          string `json:"subtype"`
	IsSidechain      bool   `json:"isSidechain"`
	IsMeta           bool   `json:"isMeta"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	TurnCompanion    bool   `json:"turnCompanion"`
	TurnOrigin       string `json:"turnOrigin"`
	Origin           struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Attachment struct {
		Type   string `json:"type"`
		Origin struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	} `json:"attachment"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// toolUse is a tool call of the assistant; command is a Bash call's.
type toolUse struct {
	id, name, command string
}

// toolResult is a tool result block of a user line.
type toolResult struct {
	id      string
	isError bool
	text    string
}

// toolUses are the tool calls of an assistant line.
func (e *turnEntry) toolUses() []toolUse {
	var blocks []struct {
		Type  string `json:"type"`
		ID    string `json:"id"`
		Name  string `json:"name"`
		Input struct {
			Command string `json:"command"`
		} `json:"input"`
	}
	if json.Unmarshal(e.Message.Content, &blocks) != nil {
		return nil
	}
	var out []toolUse
	for _, b := range blocks {
		if b.Type == "tool_use" {
			out = append(out, toolUse{b.ID, b.Name, b.Input.Command})
		}
	}
	return out
}

// parts is the text of a user line's content and its tool results. A line
// with a result block is a result line, whatever else it holds.
func (e *turnEntry) parts() (text string, results []toolResult) {
	var s string
	if json.Unmarshal(e.Message.Content, &s) == nil {
		return s, nil
	}
	var blocks []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		ToolUseID string          `json:"tool_use_id"`
		IsError   bool            `json:"is_error"`
		Content   json.RawMessage `json:"content"`
	}
	if json.Unmarshal(e.Message.Content, &blocks) != nil {
		return "", nil
	}
	var texts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
		case "tool_result":
			r := toolResult{id: b.ToolUseID, isError: b.IsError}
			var rs string
			if json.Unmarshal(b.Content, &rs) == nil {
				r.text = rs
			} else {
				var inner []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(b.Content, &inner) == nil {
					var parts []string
					for _, x := range inner {
						if x.Type == "text" {
							parts = append(parts, x.Text)
						}
					}
					r.text = strings.Join(parts, "\n")
				}
			}
			results = append(results, r)
		}
	}
	return strings.Join(texts, "\n"), results
}

// LaunchPrompt starts the first prompt qm gives a worker at its launch
// (spawn's workerPrompt). Claude Code records it as the owner's typing; the
// turn it starts is qm's, a machine's (kind "qm-launch"), so a worker's
// question in its brief's turn goes to the list (#186).
const LaunchPrompt = "You are a worker started by qm."

// origin says who wrote a user line that is not a tool result: the owner or a
// machine, OriginUnknown when Claude Code says so, and skip for a meta line
// that starts nothing.
func (e *turnEntry) origin(text string) (o Origin, kind string, skip bool) {
	if !e.IsMeta && strings.HasPrefix(text, LaunchPrompt) {
		return OriginMachine, "qm-launch", false
	}
	kind = e.Origin.Kind
	if kind == "" {
		kind = strings.ReplaceAll(e.TurnOrigin, "_", "-")
	}
	switch kind {
	case "":
	case "human":
		return OriginOwner, "human", false
	case "unknown":
		return OriginUnknown, "", false
	default:
		return OriginMachine, kind, false
	}
	// A line without either field comes from an older Claude Code: the
	// notices are told by the wrapper they come in.
	t := strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(t, "<task-notification"):
		return OriginMachine, "task-notification", false
	case strings.HasPrefix(t, "<cross-session-message"):
		return OriginMachine, "peer", false
	case e.IsMeta && strings.HasPrefix(t, "Another Claude session"):
		return OriginMachine, "peer", false
	case e.IsMeta && strings.HasPrefix(t, "[Cross-session"):
		return OriginMachine, "system", false
	case e.IsMeta:
		return OriginUnknown, "", true
	}
	return OriginOwner, "human", false
}
