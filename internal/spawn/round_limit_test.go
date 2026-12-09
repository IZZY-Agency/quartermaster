package spawn

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/reviewin"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// A review session (--type review) is a review round: past the limit it is
// refused as qm spawn review is, and a go allows it.
func TestReviewTypeRefusedPastLimit(t *testing.T) {
	hermetic(t)
	repo := repoWith(t, "README.md")
	git(t, repo, "update-ref", "refs/remotes/origin/main", "main")
	git(t, repo, "checkout", "-q", "-b", "feature")
	writeFile(t, filepath.Join(repo, "notes.txt"), "one\ntwo\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "second")
	top, branch, err := reviewin.Repo(repo)
	if err != nil {
		t.Fatal(err)
	}
	logRecord := func(kind string, round int) {
		t.Helper()
		if err := declog.Append(route.Record{Time: time.Now().UTC(), Kind: kind, Project: top, Branch: branch, Round: round}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 3; i++ {
		logRecord("review", i)
	}

	l := &fakeLauncher{}
	deps := testDeps(l)
	deps.Getenv = func(k string) string {
		if k == "QM_ROLE" {
			return "worker"
		}
		return ""
	}
	req := request(t, repo, "review")
	_, err = Worker(context.Background(), req, deps)
	if err == nil || !strings.Contains(err.Error(), "round 4 of the reviews of branch feature") || !strings.Contains(err.Error(), "past the limit of 3 rounds") ||
		!strings.Contains(err.Error(), "Send the coordinator the open findings") {
		t.Fatalf("Worker past the limit: error %v; want the refusal", err)
	}
	if len(l.specs) != 0 {
		t.Errorf("launched %d sessions past the limit, want none", len(l.specs))
	}
	if recs := records(t); len(recs) != 3 {
		t.Errorf("%d records, want the 3 seeded: a refused round logs nothing", len(recs))
	}

	// A dry run is a preview: it says the spawn would be refused.
	req.DryRun = true
	res, err := Worker(context.Background(), req, deps)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !strings.Contains(res.LimitNote, "would refuse") || !strings.Contains(res.LimitNote, "round 4") {
		t.Errorf("dry run: limit note %q, want the refusal named", res.LimitNote)
	}

	// The go allows the round.
	logRecord("go", 4)
	req.DryRun = false
	if _, err := Worker(context.Background(), req, deps); err != nil {
		t.Fatalf("Worker after the go: %v", err)
	}
	if len(l.specs) != 1 {
		t.Errorf("launched %d sessions after the go, want 1", len(l.specs))
	}
	// The go is used: the next round needs another.
	if _, err := Worker(context.Background(), req, deps); err == nil || !strings.Contains(err.Error(), "round 5 of the reviews of branch feature") {
		t.Errorf("Worker after the go was used: error %v; want round 5 refused", err)
	}
	if len(l.specs) != 1 {
		t.Errorf("launched %d sessions, want 1", len(l.specs))
	}
}
