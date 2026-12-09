package problem

import (
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"  gh pr create\n\tfails  without an error ": "gh pr create fails without an error",
		"\n \t":    "",
		"one line": "one line",
		// Control characters other than white space go: a terminal must not
		// read them, and a text of them alone is blank.
		"\x1b\x07":           "",
		"a\x1b[31mb\rc\x00d": "a[31mb cd",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCut(t *testing.T) {
	if got := Cut(" short\n"); got != "short" {
		t.Errorf("Cut kept %q", got)
	}
	got := Cut(strings.Repeat("é", MaxLen+10))
	if n := len([]rune(got)); n != MaxLen || !strings.HasSuffix(got, "…") {
		t.Errorf("Cut gave %d characters ending %q, want %d ending with …", n, got[len(got)-6:], MaxLen)
	}
	exact := strings.Repeat("a", MaxLen)
	if Cut(exact) != exact {
		t.Error("a text of MaxLen characters was cut")
	}
}

// Two wordings that differ only in case, spacing or a closing full stop are
// the same problem.
func TestKey(t *testing.T) {
	a, b := Key("The brief names cmd/qm/x.go, which does not exist."), Key("the brief names  cmd/qm/x.go, which does not exist")
	if a != b {
		t.Errorf("Key %q != %q", a, b)
	}
	if Key("gh fails") == Key("git fails") {
		t.Error("two problems share a key")
	}
}
