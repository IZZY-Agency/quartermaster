package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/reviewin"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// seedRounds logs n review rounds of the branch checked out in repo, as n
// finished reviews would have.
func seedRounds(t *testing.T, repo string, n int) {
	t.Helper()
	top, branch, err := reviewin.Repo(repo)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		r := route.Record{Time: time.Now().UTC(), Kind: "review", Project: top, Branch: branch, Round: i}
		if err := declog.Append(r); err != nil {
			t.Fatal(err)
		}
	}
}

// limitConfig writes the user config with text as its only content.
func limitConfig(t *testing.T, text string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func allowRun(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(append([]string{"allow-round"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func goRecords(t *testing.T) []route.Record {
	t.Helper()
	var gos []route.Record
	for _, r := range routeLogged(t) {
		if r.Kind == "go" {
			gos = append(gos, r)
		}
	}
	return gos
}

func TestSpawnReviewRefusedPastLimit(t *testing.T) {
	argsFile := spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "worker")
	// Jev's answers would come from a file that is not there: routing would
	// fail on it, so a refusal that names the limit was made before routing.
	t.Setenv("QM_FAKE_JEV", filepath.Join(t.TempDir(), "missing.json"))
	repo := routeRepo(t)
	seedRounds(t, repo, 3)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")

	// --round names the round to route as; the limit counts the rounds logged
	// whatever it says.
	for _, extra := range [][]string{nil, {"--round", "1"}, {"--diff", "main..feature"}} {
		args := append([]string{"--prompt", prompt, "--base", "main", "--repo", repo, "--wait"}, extra...)
		code, out, errOut := spawnRun(t, args...)
		if code != 1 || out != "" {
			t.Errorf("%v: exit %d, stdout %q; want 1 and nothing", extra, code, out)
		}
		for _, want := range []string{"round 4 of the reviews of branch feature", "limit of 3 rounds", "refused before any reviewer starts", "Send the coordinator the open findings, each with what you would do about it", "wait for its go"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("%v: stderr lacks %q:\n%s", extra, want, errOut)
			}
		}
		if strings.Contains(errOut, "its own coordinator") {
			t.Errorf("%v: a worker is told it is its own coordinator:\n%s", extra, errOut)
		}
	}
	if _, err := os.Stat(argsFile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a reviewer ran past the limit (args file: %v)", err)
	}
	if recs := routeLogged(t); len(recs) != 3 {
		t.Errorf("%d records, want the 3 seeded: a refused round logs nothing", len(recs))
	}
	// No review job was made: the state folder holds the log alone.
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster")
	if entries, err := os.ReadDir(state); err != nil || len(entries) != 1 || entries[0].Name() != "decisions.jsonl" {
		t.Errorf("state folder after refusals: %v, %v; want the decision log alone", entries, err)
	}
}

func TestSpawnReviewWithinLimit(t *testing.T) {
	spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "worker")
	repo := routeRepo(t)
	seedRounds(t, repo, 2)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	if code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait"); code != 0 {
		t.Fatalf("round 3: exit %d, stderr %q", code, errOut)
	}
}

func TestSpawnReviewNoLimitWithZero(t *testing.T) {
	spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "worker")
	limitConfig(t, `{"review":{"round_limit":0}}`)
	repo := routeRepo(t)
	seedRounds(t, repo, 5)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	if code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait"); code != 0 {
		t.Fatalf("round 6 with no limit: exit %d, stderr %q", code, errOut)
	}
}

func TestSpawnReviewLimitFromConfig(t *testing.T) {
	spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "worker")
	limitConfig(t, `{"review":{"round_limit":1}}`)
	repo := routeRepo(t)
	seedRounds(t, repo, 1)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 1 || !strings.Contains(errOut, "round 2 of the reviews of branch feature") || !strings.Contains(errOut, "past the limit of 1 round,") {
		t.Errorf("round 2 with a limit of 1: exit %d, stderr %q", code, errOut)
	}
}

func TestSpawnReviewBadLimitKeepsTheDefault(t *testing.T) {
	spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "worker")
	limitConfig(t, `{"review":{"round_limit":-2}}`)
	repo := routeRepo(t)
	seedRounds(t, repo, 3)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 1 || !strings.Contains(errOut, "review.round_limit is -2") || !strings.Contains(errOut, "limit of 3 rounds") {
		t.Errorf("a bad limit: exit %d, stderr %q; want the error named and the default, 3, kept", code, errOut)
	}
}

func TestAllowRoundAllowsOneRound(t *testing.T) {
	spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "")
	repo := routeRepo(t)
	top, _, err := reviewin.Repo(repo)
	if err != nil {
		t.Fatal(err)
	}
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	review := func() (int, string) {
		code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
		return code, errOut
	}

	// Within the limit no go is needed, and none is recorded.
	seedRounds(t, repo, 2)
	if code, out, errOut := allowRun(t, "--repo", repo); code != 0 || !strings.Contains(out, "no go is needed") {
		t.Errorf("go at round 3: exit %d, stdout %q, stderr %q; want 0 and no go needed", code, out, errOut)
	}
	if gos := goRecords(t); len(gos) != 0 {
		t.Errorf("a go within the limit was recorded: %+v", gos)
	}
	if code, errOut := review(); code != 0 {
		t.Fatalf("round 3: exit %d, stderr %q", code, errOut)
	}

	// With no coordinator above it, the session is told it is its own.
	code, errOut := review()
	if code != 1 || !strings.Contains(errOut, "round 4 of the reviews of branch feature") ||
		!strings.Contains(errOut, "its own coordinator") || !strings.Contains(errOut, "qm allow-round") {
		t.Fatalf("round 4 before the go: exit %d, stderr %q", code, errOut)
	}

	code, out, errOut := allowRun(t, "--repo", repo)
	if code != 0 || !strings.Contains(out, "round 4 of the reviews of branch feature") {
		t.Fatalf("go: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	gos := goRecords(t)
	if len(gos) != 1 || gos[0].Project != top || gos[0].Branch != "feature" || gos[0].Round != 4 {
		t.Fatalf("go records %+v, want one for round 4 of feature in %s", gos, top)
	}
	// A second go before the round runs allows nothing more.
	if code, out, _ := allowRun(t, "--repo", repo); code != 0 || !strings.Contains(out, "no go is needed") {
		t.Errorf("second go: exit %d, stdout %q; want no go needed", code, out)
	}
	if gos := goRecords(t); len(gos) != 1 {
		t.Errorf("%d go records after a second go, want 1", len(gos))
	}

	if code, errOut := review(); code != 0 {
		t.Fatalf("round 4 after the go: exit %d, stderr %q", code, errOut)
	}
	if code, errOut := review(); code != 1 || !strings.Contains(errOut, "round 5 of the reviews of branch feature") {
		t.Errorf("round 5 after one go: exit %d, stderr %q; want it refused", code, errOut)
	}
}

func TestAllowRoundRefusedInQMSession(t *testing.T) {
	routeHermetic(t)
	repo := routeRepo(t)
	seedRounds(t, repo, 3)
	for _, role := range []string{"worker", "reviewer"} {
		t.Setenv("QM_ROLE", role)
		code, out, errOut := allowRun(t, "--repo", repo)
		if code != 1 || out != "" || !strings.Contains(errOut, "QM_ROLE") || !strings.Contains(errOut, "the go is the coordinator's") {
			t.Errorf("QM_ROLE=%s: exit %d, stdout %q, stderr %q; want it refused", role, code, out, errOut)
		}
	}
	if gos := goRecords(t); len(gos) != 0 {
		t.Errorf("a go was recorded in a session qm started: %+v", gos)
	}
}

func TestAllowRoundNoLimit(t *testing.T) {
	routeHermetic(t)
	t.Setenv("QM_ROLE", "")
	limitConfig(t, `{"review":{"round_limit":0}}`)
	repo := routeRepo(t)
	seedRounds(t, repo, 5)
	if code, out, errOut := allowRun(t, "--repo", repo); code != 0 || !strings.Contains(out, "no go is needed") {
		t.Errorf("exit %d, stdout %q, stderr %q; want no go needed", code, out, errOut)
	}
	if gos := goRecords(t); len(gos) != 0 {
		t.Errorf("a go with no limit was recorded: %+v", gos)
	}
}

func TestRouteReviewShowsRefusal(t *testing.T) {
	routeHermetic(t)
	t.Setenv("QM_ROLE", "worker")
	repo := routeRepo(t)
	seedRounds(t, repo, 3)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	var out, errOut bytes.Buffer
	code := run([]string{"route", "review", "--prompt", prompt, "--base", "main", "--repo", repo}, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "(row fix-check)") {
		t.Fatalf("exit %d, stdout %q, stderr %q; want the decision", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "qm spawn review would refuse it") || !strings.Contains(errOut.String(), "round 4 of the reviews of branch feature") {
		t.Errorf("stderr does not say the round would be refused:\n%s", errOut.String())
	}
	if recs := routeLogged(t); len(recs) != 3 {
		t.Errorf("%d records, want the 3 seeded", len(recs))
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"route", "review", "--prompt", prompt, "--base", "main", "--repo", repo, "--round", "2"}, &out, &errOut); code != 0 ||
		!strings.Contains(errOut.String(), "would refuse it") {
		t.Errorf("--round 2: exit %d, stderr %q; the limit counts the rounds logged", code, errOut.String())
	}
}

func TestRouteReviewWithinLimitSaysNothing(t *testing.T) {
	routeHermetic(t)
	t.Setenv("QM_ROLE", "worker")
	repo := routeRepo(t)
	seedRounds(t, repo, 2)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	var out, errOut bytes.Buffer
	if code := run([]string{"route", "review", "--prompt", prompt, "--base", "main", "--repo", repo}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if strings.Contains(errOut.String(), "refuse") {
		t.Errorf("round 3 is said to be refused:\n%s", errOut.String())
	}
}

// futureCommit commits a change on the checked-out branch, dated an hour from
// now, so a review based on it forks after every record already logged.
func futureCommit(t *testing.T, repo, file string) {
	t.Helper()
	routeFile(t, repo, file, file+"\n")
	routeGit(t, repo, "add", ".")
	date := time.Now().Add(time.Hour).Format(time.RFC3339)
	cmd := exec.Command("git", "-C", repo, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", file)
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+date, "GIT_AUTHOR_DATE="+date)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
}

// A --base newer than the logged rounds does not start the count again: the
// limit counts against the default base whatever --base says, and so does the
// go.
func TestRoundLimitIgnoresBase(t *testing.T) {
	argsFile := spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "worker")
	repo := routeRepo(t)
	seedRounds(t, repo, 3)
	futureCommit(t, repo, "third.txt")
	futureCommit(t, repo, "fourth.txt")
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	for _, extra := range [][]string{{"--base", "feature~1"}, {"--base", "feature~1", "--diff", "feature~1..feature"}} {
		code, _, errOut := spawnRun(t, append([]string{"--prompt", prompt, "--repo", repo, "--wait"}, extra...)...)
		if code != 1 || !strings.Contains(errOut, "round 4 of the reviews of branch feature") {
			t.Errorf("%v: exit %d, stderr %q; want round 4 refused", extra, code, errOut)
		}
	}
	if _, err := os.Stat(argsFile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a reviewer ran past the limit (args file: %v)", err)
	}
}

// A go is for one round: with older history past the limit it allows the
// next round, and raising the limit later does not bring a used go back.
func TestGoIsForItsRound(t *testing.T) {
	spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "")
	repo := routeRepo(t)
	seedRounds(t, repo, 5)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	review := func() (int, string) {
		code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
		return code, errOut
	}
	if code, out, errOut := allowRun(t, "--repo", repo); code != 0 || !strings.Contains(out, "round 6 of the reviews of branch feature") {
		t.Fatalf("go at round 6: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, errOut := review(); code != 0 {
		t.Fatalf("round 6 after its go: exit %d, stderr %q", code, errOut)
	}
	// Round 7 under a limit raised to 6: the go given for round 6 is spent.
	limitConfig(t, `{"review":{"round_limit":6}}`)
	if code, errOut := review(); code != 1 || !strings.Contains(errOut, "round 7 of the reviews of branch feature") || !strings.Contains(errOut, "past the limit of 6 rounds") {
		t.Errorf("round 7 with the limit at 6: exit %d, stderr %q; want it refused", code, errOut)
	}
}

// With the limit at 0 nothing is counted for it: an unreadable log does not
// stop a review routed with --round, and a preview that cannot count warns.
func TestRoundLimitUnreadableLog(t *testing.T) {
	routeHermetic(t)
	t.Setenv("QM_ROLE", "worker")
	repo := routeRepo(t)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	// A log that is a symbolic link is refused by every read.
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere.jsonl"), filepath.Join(state, "decisions.jsonl")); err != nil {
		t.Fatal(err)
	}
	args := []string{"route", "review", "--prompt", prompt, "--base", "main", "--repo", repo, "--round", "2"}
	var out, errOut bytes.Buffer
	if code := run(args, &out, &errOut); code != 0 || !strings.Contains(errOut.String(), "round limit not checked") {
		t.Errorf("default limit: exit %d, stderr %q; want the decision and a warning", code, errOut.String())
	}
	limitConfig(t, `{"review":{"round_limit":0}}`)
	out.Reset()
	errOut.Reset()
	if code := run(args, &out, &errOut); code != 0 || errOut.Len() != 0 {
		t.Errorf("limit 0: exit %d, stderr %q; want the decision and nothing else", code, errOut.String())
	}
}

// A job runs once: qm spawn review --run on a job that has ended runs no
// reviewer again.
func TestReviewJobRunsOnce(t *testing.T) {
	argsFile := spawnHermetic(t, oneP1)
	repo := routeRepo(t)
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	code, out, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	id := strings.Fields(out)[1]
	if code, _, errOut := spawnRun(t, "--run", id); code == 0 || !strings.Contains(errOut, "runs once") {
		t.Errorf("--run of an ended job: exit %d, stderr %q; want it refused", code, errOut)
	}
	b, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 1 {
		t.Errorf("the reviewer ran %d times, want 1", n)
	}
	if recs := routeLogged(t); len(recs) != 1 {
		t.Errorf("%d records, want 1", len(recs))
	}
}

// The previews of a review session say when its round would be refused, and
// a go given with qm allow-round is used by one, whichever command runs it.
func TestReviewSessionPreviewAndGo(t *testing.T) {
	spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "worker")
	t.Setenv("QM_WORKER_PLUGIN", t.TempDir())
	repo := routeRepo(t)
	seedRounds(t, repo, 3)
	brief := routeFile(t, t.TempDir(), "brief.md", "Check that the notes file reads well.\n")
	preview := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 0 {
			t.Fatalf("%v: exit %d, stderr %q", args[:2], code, errOut.String())
		}
		return errOut.String()
	}
	route := []string{"route", "worker", "--brief", brief, "--type", "review", "--repo", repo}
	dry := []string{"spawn", "worker", "--brief", brief, "--type", "review", "--size", "S", "--hint", "sonnet/low", "--name", "rv", "--cwd", repo, "--dry-run"}
	if e := preview(route...); !strings.Contains(e, "qm spawn worker would refuse it: round 4 of the reviews of branch feature") {
		t.Errorf("route worker --type review: stderr %q; want the refusal previewed", e)
	}
	if e := preview(dry...); !strings.Contains(e, "would refuse it: round 4") {
		t.Errorf("spawn worker --type review --dry-run: stderr %q; want the refusal previewed", e)
	}

	t.Setenv("QM_ROLE", "")
	if code, _, errOut := allowRun(t, "--repo", repo); code != 0 {
		t.Fatalf("go: exit %d, stderr %q", code, errOut)
	}
	t.Setenv("QM_ROLE", "worker")
	if e := preview(route...); strings.Contains(e, "refuse") {
		t.Errorf("route after the go: stderr %q; want no refusal", e)
	}
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	if code, _, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait"); code != 0 {
		t.Fatalf("round 4 after the go: exit %d, stderr %q", code, errOut)
	}
	if e := preview(dry...); !strings.Contains(e, "would refuse it: round 5") {
		t.Errorf("dry run after the go was used: stderr %q; want round 5 refused", e)
	}
	if recs := routeLogged(t); len(recs) != 5 {
		t.Errorf("%d records, want 3 seeded, the go and round 4: previews log nothing", len(recs))
	}
}

// Reviews run as Claude Agent calls (logged by the reviewer-model rule) are
// outside the limit: they do not use it up, though routing counts them.
func TestAgentReviewsOutsideLimit(t *testing.T) {
	spawnHermetic(t, oneP1)
	t.Setenv("QM_ROLE", "worker")
	repo := routeRepo(t)
	top, branch, err := reviewin.Repo(repo)
	if err != nil {
		t.Fatal(err)
	}
	seedRounds(t, repo, 2)
	for range 3 {
		r := route.Record{Time: time.Now().UTC(), Kind: "review", Project: top, Branch: branch, Detail: `{"verdict":"agent","p1":0,"p2":0,"p3":0}`}
		if err := declog.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	prompt := routeFile(t, t.TempDir(), "prompt.md", "Check that the notes file reads well.\n")
	code, out, errOut := spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 0 || !strings.Contains(out, "round 6 re-checks") {
		t.Fatalf("third qm round, sixth for routing: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, _, errOut = spawnRun(t, "--prompt", prompt, "--base", "main", "--repo", repo, "--wait")
	if code != 1 || !strings.Contains(errOut, "round 4 of the reviews of branch feature") || !strings.Contains(errOut, "Agent-tool reviews are not counted") {
		t.Errorf("fourth qm round: exit %d, stderr %q; want round 4 refused, the count named", code, errOut)
	}
}
