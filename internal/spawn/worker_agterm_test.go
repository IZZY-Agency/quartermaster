package spawn

import (
	"context"
	"slices"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

// Under agterm a worker tied to a qm up project opens right after the tab of
// the session that spawns it (the anchor), never in a workspace by name, and
// no workspace is created; an explicit --workspace still wins.
func TestTiedWorkerUnderAgtermOpensAfterTheSpawnersTab(t *testing.T) {
	hermetic(t)
	repo := repoWith(t, "README.md")
	var news [][]string
	a := launch.Agterm{Bin: "agtermctl", Anchor: "t-coord", Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) > 1 && args[0] == "session" && args[1] == "new" {
			news = append(news, args)
		}
		return []byte(`{"ok":true,"result":{"id":"s-9"}}`), nil
	}}
	req := request(t, repo, "docs")
	req.UpProject, req.UpWorkspace, req.WorkspaceName = "try-00000000", "try", "try"
	if _, err := Worker(context.Background(), req, testDeps(a)); err != nil {
		t.Fatal(err)
	}
	if len(news) != 1 {
		t.Fatalf("session new calls %q", news)
	}
	n := news[0]
	if i := slices.Index(n, "--after"); i < 0 || n[i+1] != "t-coord" || slices.Contains(n, "--workspace-name") || slices.Contains(n, "--create-workspace") {
		t.Errorf("session new %q, want --after t-coord and no workspace by name", n)
	}

	news = nil
	req = request(t, repo, "docs")
	req.UpProject, req.UpWorkspace, req.Workspace = "try-00000000", "try", "ws-7"
	if _, err := Worker(context.Background(), req, testDeps(a)); err != nil {
		t.Fatal(err)
	}
	if n := news[0]; !slices.Contains(n, "ws-7") || slices.Contains(n, "--after") {
		t.Errorf("session new %q, want the explicit workspace", n)
	}
}
