package spawn

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A plugin list that cannot be read is a fixed reason; its error is kept for
// stderr, not for the log.
func TestPluginReadErrorIsNotRecorded(t *testing.T) {
	hermetic(t)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	manifest := filepath.Join(claude, "plugins", "synced", "one", "manifest.json")
	if err := os.MkdirAll(filepath.Dir(manifest), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, manifest, "not json")
	res, err := Worker(context.Background(), request(t, repoWith(t, "README.md"), "docs"), testDeps(&fakeLauncher{}))
	if err != nil {
		t.Fatal(err)
	}
	recs := records(t)
	if len(recs) != 1 || recs[0].Decision == nil {
		t.Fatalf("records %+v", recs)
	}
	if !slices.Contains(recs[0].Decision.Reasons, "claude.ai plugins not read") {
		t.Errorf("reasons %q", recs[0].Decision.Reasons)
	}
	if !slices.ContainsFunc(res.Decision.Errors, func(e string) bool { return strings.Contains(e, manifest) }) {
		t.Errorf("errors %q", res.Decision.Errors)
	}
}
