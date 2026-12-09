package transcript

import (
	"os"
	"path/filepath"
	"testing"
)

// A worker's first prompt is typed by qm at its launch, though Claude Code
// records it as the owner's: the turn it starts is a machine's (#186). Any
// other text the owner types stays the owner's.
func TestLaunchPromptIsMachine(t *testing.T) {
	for _, tc := range []struct {
		text string
		want Origin
	}{
		{LaunchPrompt + " Your task is the file /tmp/brief.md.", OriginMachine},
		{"Please explain the plan.", OriginOwner},
		{"I said: " + LaunchPrompt, OriginOwner},
	} {
		path := filepath.Join(t.TempDir(), "t.jsonl")
		line := `{"type":"user","origin":{"kind":"human"},"turnOrigin":"human","message":{"role":"user","content":` + quote(tc.text) + `}}` + "\n"
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		turn, err := CurrentTurn(path, "")
		if err != nil {
			t.Fatal(err)
		}
		if turn.Origin != tc.want {
			t.Errorf("%q: origin %q, want %q", tc.text, turn.Origin, tc.want)
		}
		if tc.want == OriginMachine && turn.Kind != "qm-launch" {
			t.Errorf("%q: kind %q, want qm-launch", tc.text, turn.Kind)
		}
	}
}

func quote(s string) string {
	b := []byte{'"'}
	for _, r := range s {
		if r == '"' || r == '\\' {
			b = append(b, '\\')
		}
		b = append(b, string(r)...)
	}
	return string(append(b, '"'))
}
