// Package problem holds what qm keeps of a problem that a session or a
// reviewer found with its task or environment (a missing file, a tool that
// fails without an error, a brief that contradicts the code): a record of
// kind Kind in the decision log, its text in Detail. qm problem writes one, a
// review job one per problem its reviewer reports; the watch tells the
// coordinator, and qm report groups them. A problem is a task problem, which
// somebody has to act on, or an environment problem, a condition of a
// reviewer's own surroundings, which wakes nobody and is counted by its cause
// (the record's ProblemKind and Cause).
package problem

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// Kind is the record kind of a problem.
	Kind = "problem"
	// FromReview is the Record.Type of a problem a reviewer reported; Name is
	// then the review's id.
	FromReview = "review"
	// MaxLen is the longest text a problem keeps, in characters: enough to
	// name what is broken, too short for file contents.
	MaxLen = 500
)

// The kinds of a problem, a record's ProblemKind. A record from before qm
// kept the kind has none, and what reads it says so instead of guessing.
const (
	// Task is what the coordinator must act on: a brief that contradicts the
	// code, a check the verdict needed and the reviewer could not run. qm
	// problem always records this kind.
	Task = "task"
	// Environment is something the review prompt promises the reviewer (a
	// change file, a subagent, a named check) that stayed broken to the end
	// but prevented no check the verdict needed. Only a reviewer reports one;
	// a tool that only the user's own instructions name, and that it did
	// without, is no problem (reviewin's guide in the prompt).
	Environment = "environment"
)

// CauseOther is the cause of an environment problem that has none of the
// others.
const CauseOther = "other"

// NoText is the text of a problem the reviewer gave none: it is a task problem,
// so somebody looks at what is wrong.
const NoText = "(the reviewer gave no text)"

// Causes are the causes of an environment problem, in the findings schema's
// order: a file that is not there, a tool that is not available, a subagent
// that failed, the sandbox refusing a write or the network, any other.
var Causes = []string{"missing-file", "missing-tool", "subagent-failed", "sandbox-refused", CauseOther}

// Found is one problem of a review's findings.
type Found struct {
	Kind string `json:"kind"`
	// Cause is one of Causes for an environment problem, "" for a task one.
	Cause string `json:"cause,omitempty"`
	Text  string `json:"text"`
}

// Clean is text on one line and safe in a terminal: each run of white space,
// line breaks included, is one space, other control characters are dropped,
// and the ends are trimmed.
func Clean(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

// Cut is Clean(text) cut to MaxLen characters, the last of them "…" when it
// was longer.
func Cut(text string) string {
	s := Clean(text)
	if utf8.RuneCountInString(s) <= MaxLen {
		return s
	}
	return string([]rune(s)[:MaxLen-1]) + "…"
}

// Key is what makes two problems the same in qm report: the text clean, in
// lower case, without a closing full stop.
func Key(text string) string {
	return strings.TrimRight(strings.ToLower(Clean(text)), ".")
}

// Counted is n things: "1 review", "2 reviews".
func Counted(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}
