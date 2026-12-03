package watch

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
)

// DoingWidth is the width, in characters, of the DOING column of a check-in:
// longer text is cut and ends with an ellipsis.
const DoingWidth = 40

// Checkin is a check-in's text: a heading saying it is a check-in, made after
// the time given and not an event, then one line per row in the style of
// Table: its name, state (a waiting worker's with how long it has waited),
// AGE (time since it was spawned), LAST WRITE (time since its transcript was
// last written to), CONTEXT and what it is DOING (the tool and target doing
// returns for it; nil for none), as one line without control characters, cut
// to DoingWidth. labels adds "(label)" to a state, as for Table. now is the
// time the ages are measured at.
func Checkin(rows []Row, labels map[string]string, now time.Time, after time.Duration, doing func(Row) (tool, target string)) string {
	noun := "workers"
	if len(rows) == 1 {
		noun = "worker"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "qm watch: check-in after %s, not an event (nothing stopped, went silent, waited too long or went away); %d %s unfinished\n", Duration(after), len(rows), noun)
	lines := [][]string{{"NAME", "STATE", "AGE", "LAST WRITE", "CONTEXT", "DOING"}}
	for _, r := range rows {
		state := string(r.State)
		if (r.State == Waiting || r.State == LongWait) && !r.WaitingAt.IsZero() {
			state += " " + Duration(max(now.Sub(r.WaitingAt), 0))
		}
		if l := labels[r.SessionID]; l != "" {
			state += " (" + l + ")"
		}
		var age, wrote, what string
		if !r.Started.IsZero() {
			age = Duration(max(now.Sub(r.Started), 0))
		}
		if !r.Wrote.IsZero() {
			wrote = Duration(max(now.Sub(r.Wrote), 0))
		}
		if doing != nil {
			tool, target := doing(r)
			what = doingText(tool, target)
		}
		lines = append(lines, []string{plain.Line(r.Name), plain.Line(state), age, wrote, r.ContextText(), what})
	}
	for _, l := range grid(lines, utf8.RuneCountInString) {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}

// doingText is a tool and its target as one line of at most DoingWidth
// characters, without control characters; "" without a tool.
func doingText(tool, target string) string {
	s := strings.Join(strings.Fields(plain.Line(tool)+" "+plain.Line(target)), " ")
	if utf8.RuneCountInString(s) <= DoingWidth {
		return s
	}
	return string([]rune(s)[:DoingWidth-1]) + "…"
}
