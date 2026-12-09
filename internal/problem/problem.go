// Package problem holds what qm keeps of a problem that a session or a
// reviewer found with its task or environment (a missing file, a tool that
// fails without an error, a brief that contradicts the code): a record of
// kind Kind in the decision log, its text in Detail. qm problem writes one, a
// review job one per problem its reviewer reports; the watch tells the
// coordinator, and qm report groups them.
package problem

import (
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
