package questions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileByRecordsAsker(t *testing.T) {
	isolate(t)
	q, err := FileBy(proj, "api-worker", draft(), t0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Load(proj, q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Asker != "api-worker" || got.ByCoordinator() {
		t.Errorf("asker %q, by coordinator %v; want api-worker, false", got.Asker, got.ByCoordinator())
	}
	c, err := File(proj, draft(), t0)
	if err != nil {
		t.Fatal(err)
	}
	if c.Asker != "" || !c.ByCoordinator() {
		t.Errorf("File: asker %q, want the coordinator's", c.Asker)
	}
}

func TestFileByRefusesBadAsker(t *testing.T) {
	isolate(t)
	for _, a := range []string{"../x", "a b", strings.Repeat("a", 65), "x\n"} {
		if _, err := FileBy(proj, a, draft(), t0); err == nil {
			t.Errorf("asker %q filed", a)
		}
	}
}

// A file written before the asker existed has no such field: it reads as
// the coordinator's, and a stored bad asker is refused.
func TestOldFileReadsAsCoordinators(t *testing.T) {
	dir := isolate(t)
	q, err := File(proj, draft(), t0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, q.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "asker") {
		t.Fatalf("a coordinator's question writes an asker field:\n%s", b)
	}
	got, err := Load(proj, q.ID)
	if err != nil || !got.ByCoordinator() {
		t.Fatalf("old file: %+v, %v", got, err)
	}
	bad := strings.Replace(string(b), `"state"`, `"asker": "../etc",`+"\n  \"state\"", 1)
	if err := os.WriteFile(filepath.Join(dir, q.ID+".json"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(proj, q.ID); err == nil {
		t.Error("a stored bad asker was read")
	}
}
