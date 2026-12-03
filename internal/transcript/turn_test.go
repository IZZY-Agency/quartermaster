package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const turnMarker = "File it with qm ask FILE."

func TestCurrentTurnOrigin(t *testing.T) {
	cases := []struct {
		file   string
		origin Origin
		kind   string
	}{
		{"owner.jsonl", OriginOwner, "human"},
		{"owner-no-origin.jsonl", OriginOwner, "human"},
		{"owner-blocks.jsonl", OriginOwner, "human"},
		{"peer.jsonl", OriginMachine, "peer"},
		{"peer-no-origin.jsonl", OriginMachine, "peer"},
		{"peer-session-prefix.jsonl", OriginMachine, "peer"},
		{"task.jsonl", OriginMachine, "task-notification"},
		{"task-no-origin.jsonl", OriginMachine, "task-notification"},
		{"system-notice.jsonl", OriginMachine, "system"},
		{"unknown-kind.jsonl", OriginMachine, "scheduled"},
		{"owner-after-machine.jsonl", OriginOwner, "human"},
		{"owner-meta-skipped.jsonl", OriginOwner, "human"},
		{"owner-caveat.jsonl", OriginOwner, "human"},
		// A message the owner types while a turn runs is the owner's.
		{"owner-queued.jsonl", OriginOwner, "human"},
		// A notice that arrives in a turn the owner started does not change it.
		{"machine-queued.jsonl", OriginOwner, "human"},
		{"sidechain-ignored.jsonl", OriginOwner, "human"},
		// A tool result with a text block is still a result; a companion line
		// does not open the turn; owner prose is not a notice.
		{"result-with-text.jsonl", OriginMachine, "peer"},
		{"companion.jsonl", OriginMachine, "peer"},
		{"owner-prose-prefix.jsonl", OriginOwner, "human"},
		// What cannot be told is unknown, never machine.
		{"compact.jsonl", OriginUnknown, ""},
		{"compact-boundary.jsonl", OriginUnknown, ""},
		{"unknown-origin.jsonl", OriginUnknown, ""},
		{"no-user.jsonl", OriginUnknown, ""},
		{"garbage.jsonl", OriginUnknown, ""},
	}
	for _, c := range cases {
		got, err := CurrentTurn("testdata/turn/"+c.file, turnMarker)
		if err != nil {
			t.Errorf("%s: %v", c.file, err)
			continue
		}
		if got.Origin != c.origin || got.Kind != c.kind {
			t.Errorf("%s: origin %q kind %q, want %q %q", c.file, got.Origin, got.Kind, c.origin, c.kind)
		}
	}
}

// TestCurrentTurnUnreadLastLine: when the newest line is longer than the
// window it is not read, and the older lines say nothing about who started
// the turn.
func TestCurrentTurnUnreadLastLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	data := `{"type":"user","isMeta":true,"origin":{"kind":"peer"},"message":{"role":"user","content":"A message from worker-a."}}` + "\n" +
		`{"type":"user","origin":{"kind":"human"},"message":{"role":"user","content":[{"type":"image","source":{"data":"` + strings.Repeat("A", 4000) + `"}}]}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := currentTurn(path, "", 1000)
	if err != nil || got.Origin != OriginUnknown {
		t.Errorf("window under the last line: %+v, %v; want unknown", got, err)
	}
	got, err = currentTurn(path, "", 1<<20)
	if err != nil || got.Origin != OriginOwner {
		t.Errorf("window over the last line: %+v, %v; want the owner", got, err)
	}
}

func TestCurrentTurnMissingFile(t *testing.T) {
	if _, err := CurrentTurn("testdata/turn/none.jsonl", turnMarker); err == nil {
		t.Error("a missing file gave no error")
	}
}

func TestCurrentTurnFiled(t *testing.T) {
	got, err := CurrentTurn("testdata/turn/filed.jsonl", turnMarker)
	if err != nil {
		t.Fatal(err)
	}
	// The id of an earlier turn is not this turn's; both result shapes are
	// read, each matched to the qm ask call it answers.
	if want := []string{"0abc123", "0abc124-2"}; !reflect.DeepEqual(got.Filed, want) {
		t.Errorf("filed %v, want %v", got.Filed, want)
	}
	if got.Marked {
		t.Error("marked without a denial")
	}
	// Not a filing: a sub-agent's result, another command's output that holds
	// the words, a qm ask that failed.
	for _, f := range []string{"sidechain-ignored", "filed-spoof", "filed-failed"} {
		got, err = CurrentTurn("testdata/turn/"+f+".jsonl", turnMarker)
		if err != nil || len(got.Filed) != 0 {
			t.Errorf("%s: filed %v, %v; want none", f, got.Filed, err)
		}
	}
}

func TestCurrentTurnMarked(t *testing.T) {
	got, err := CurrentTurn("testdata/turn/denied.jsonl", turnMarker)
	if err != nil || !got.Marked {
		t.Errorf("denied this turn: marked %v, %v", got.Marked, err)
	}
	got, err = CurrentTurn("testdata/turn/denied-earlier.jsonl", turnMarker)
	if err != nil || got.Marked {
		t.Errorf("denied in an earlier turn: marked %v, %v", got.Marked, err)
	}
	// Only a denied AskUserQuestion call counts: another tool's error that
	// quotes the sentence does not.
	got, err = CurrentTurn("testdata/turn/denied-quoted.jsonl", turnMarker)
	if err != nil || got.Marked {
		t.Errorf("a quoted denial: marked %v, %v", got.Marked, err)
	}
	// An empty marker marks nothing.
	got, _ = CurrentTurn("testdata/turn/denied.jsonl", "")
	if got.Marked {
		t.Error("an empty marker marked")
	}
}
