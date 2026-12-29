package claudecode

import (
	"context"
	"strings"
	"testing"
	"time"
)

// namedFile is a whole session object of process pid, started when tailProc's
// process did.
func namedFile(pid int, id, start string) string {
	s := sessionJSON(pid, id)
	return s[:len(s)-1] + `,"procStart":"` + start + `"}`
}

const tailStart = "Fri Nov 20 09:00:00 2026"

var tailProc = Proc{PID: 101, Start: tailStart, Cmd: "claude"}

// utcStart is the process start time lstart as Claude Code writes it: in UTC.
func utcStart(t *testing.T, lstart string) string {
	t.Helper()
	at, err := time.ParseInLocation(lstartLayout, lstart, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	return at.UTC().Format(lstartLayout)
}

// A whole object that names the file's process, with other bytes behind it (a
// rewrite that did not shorten the file), is read.
func TestLiveBytesAfterObject(t *testing.T) {
	// The process's start time in UTC, which is what Claude Code writes.
	start := utcStart(t, tailStart)
	whole := namedFile(101, id101, start)
	older := namedFile(101, id202, start)
	for name, content := range map[string]string{
		"a brace":              whole + "}",
		"the tail of an older": whole + older[len(older)/2:],
		"another object":       whole + older,
		"a newline":            whole + "\n",
		"white space, then }":  whole + " \r\n\t}",
		"zero bytes":           whole + "\x00\x00",
	} {
		t.Run(name, func(t *testing.T) {
			dir := incompleteDir(t, func() { t.Error("waited to read the file again") })
			writeSession(t, dir, "101.json", content)
			got, err := LiveComplete(context.Background(), dir, []Proc{tailProc})
			if err != nil || len(got) != 1 || got[id101].PID != 101 || got[id101].Cwd != "/w" {
				t.Errorf("LiveComplete = %+v, %v, want the first object's session", got, err)
			}
			live, err := Live(dir, []Proc{tailProc})
			if err != nil || len(live) != 1 || live[id101].PID != 101 {
				t.Errorf("Live = %+v, %v, want the first object's session", live, err)
			}
			if id := SessionFileID(dir, tailProc); id != id101 {
				t.Errorf("SessionFileID = %q, want %q", id, id101)
			}
		})
	}
}

// Anything else with bytes behind it stays unread.
func TestLiveBytesAfterUnusableValue(t *testing.T) {
	// Every case carries the process's start time where it can, so that each
	// is refused for its own fault.
	start := utcStart(t, tailStart)
	whole := namedFile(101, id101, start)
	field := `,"procStart":"` + start + `"`
	for name, content := range map[string]string{
		"another process":  namedFile(7, id101, start) + "}",
		"no session":       `{"pid":101` + field + `}}`,
		"no pid":           `{"sessionId":"` + id101 + `"` + field + `}}`,
		"first cut short":  whole[:len(whole)-1],
		"cut, then whole":  `{"pid":101,` + whole,
		"an array":         "[" + whole + "]}",
		"a string":         `"x"` + whole,
		"null":             "null" + whole,
		"a wrong type":     `{"pid":101,"sessionId":"` + id101 + `","cwd":1` + field + `}}`,
		"bytes before one": "}" + whole,
	} {
		t.Run(name, func(t *testing.T) {
			dir := incompleteDir(t, nil)
			path := writeSession(t, dir, "101.json", content)
			got, _ := wantIncomplete(t, dir, []Proc{tailProc}, path)
			if len(got) != 0 {
				t.Errorf("LiveComplete = %+v, want no session", got)
			}
			if live, err := Live(dir, []Proc{tailProc, {PID: 7, Cmd: "claude"}}); err != nil || len(live) != 0 {
				t.Errorf("Live = %+v, %v, want no session", live, err)
			}
			if id := SessionFileID(dir, tailProc); id != "" {
				t.Errorf("SessionFileID = %q, want none", id)
			}
		})
	}
}

// A file not named by a pid keeps the whole-file reading.
func TestLiveBytesAfterObjectWithoutPIDName(t *testing.T) {
	dir := incompleteDir(t, nil)
	path := writeSession(t, dir, "x.json", namedFile(101, id101, utcStart(t, tailStart))+"}")
	if got, _ := wantIncomplete(t, dir, []Proc{tailProc}, path); len(got) != 0 {
		t.Errorf("LiveComplete = %+v, want no session", got)
	}
	if live, err := Live(dir, []Proc{tailProc}); err != nil || len(live) != 0 {
		t.Errorf("Live = %+v, %v, want no session", live, err)
	}
}

// Such a file is used only with proof that the running process wrote it: its
// start time. Without it, or with another instant's, it stays unread and is
// read again as any half-written one.
func TestLiveBytesAfterObjectWithoutProof(t *testing.T) {
	for name, content := range map[string]string{
		"no start time":                 sessionJSON(101, id101) + "}",
		"another start time":            namedFile(101, id101, "Thu Nov 12 09:00:00 2026") + "}",
		"a start time of no known form": namedFile(101, id101, "12345") + "}",
	} {
		t.Run(name, func(t *testing.T) {
			waits := 0
			dir := incompleteDir(t, func() { waits++ })
			path := writeSession(t, dir, "101.json", content)
			got, inc := wantIncomplete(t, dir, []Proc{tailProc}, path)
			if len(got) != 0 || waits != liveRetries || !strings.Contains(inc.Error(), "start time") {
				t.Errorf("LiveComplete = %+v, %v after %d waits, want no session, the start time named, %d waits", got, inc, waits, liveRetries)
			}
			if live, err := Live(dir, []Proc{tailProc}); err != nil || len(live) != 0 {
				t.Errorf("Live = %+v, %v, want no session", live, err)
			}
			if id := SessionFileID(dir, tailProc); id != "" {
				t.Errorf("SessionFileID = %q, want none", id)
			}
		})
	}
}

// An intact file needs no start time.
func TestLiveIntactFileWithoutStart(t *testing.T) {
	dir := incompleteDir(t, nil)
	writeSession(t, dir, "101.json", sessionJSON(101, id101))
	got, err := LiveComplete(context.Background(), dir, []Proc{tailProc})
	if err != nil || got[id101].PID != 101 || SessionFileID(dir, tailProc) != id101 {
		t.Errorf("LiveComplete = %+v, %v, want the session", got, err)
	}
}
