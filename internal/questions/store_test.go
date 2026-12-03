package questions

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/policy"
)

const proj = "demo-0123abcd"

func isolate(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	t.Setenv("XDG_STATE_HOME", d)
	return filepath.Join(d, "quartermaster", "questions", proj)
}

var t0 = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func draft() Draft {
	return Draft{
		Title:      "Which retry policy?",
		Context:    "A worker waits on this.",
		Options:    []Option{{Text: "three tries"}, {Text: "five tries"}},
		Pick:       1,
		PickReason: "cheaper",
		Blocks:     "worker a",
		Blocking:   true,
		Link:       "https://example.com/mock",
		Issue:      "#1",
	}
}

func TestFileRoundTrip(t *testing.T) {
	dir := isolate(t)
	q, err := File(proj, draft(), t0)
	if err != nil {
		t.Fatal(err)
	}
	if q.V != 1 || q.State != StateOpen || q.Project != proj || !q.Created.Equal(t0) || !ValidID(q.ID) {
		t.Fatalf("filed %+v", q)
	}
	got, err := Load(proj, q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != q.Title || got.Context != q.Context || !slices.Equal(got.Options, q.Options) ||
		got.Pick != 1 || got.PickReason != "cheaper" || got.Blocks != "worker a" || !got.Blocking ||
		got.Link != q.Link || got.Issue != "#1" || got.State != StateOpen {
		t.Errorf("read back %+v, want %+v", got, q)
	}
	for _, p := range []string{dir, filepath.Dir(dir)} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v err %v", p, fi.Mode().Perm(), err)
		}
	}
	fi, err := os.Stat(filepath.Join(dir, q.ID+".json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v err %v", fi.Mode().Perm(), err)
	}
	// No temporary file is left behind.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("left %s", e.Name())
		}
	}
	// The stored JSON names its fields as the contract says.
	b, _ := os.ReadFile(filepath.Join(dir, q.ID+".json"))
	for _, k := range []string{`"v": 1`, `"id"`, `"project"`, `"created"`, `"title"`, `"context"`, `"options"`, `"text"`, `"pick"`, `"pick_reason"`, `"blocks"`, `"blocking"`, `"visual"`, `"link"`, `"issue"`, `"state": "open"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("stored file lacks %s:\n%s", k, b)
		}
	}
}

func TestIDsUniqueAndSortable(t *testing.T) {
	isolate(t)
	var ids []string
	for i := range 5 {
		q, err := File(proj, draft(), t0.Add(time.Duration(i/2)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, q.ID)
	}
	later, err := File(proj, draft(), t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ids = append(ids, later.ID)
	if !slices.IsSorted(ids) {
		t.Errorf("ids not sorted by time: %v", ids)
	}
	if len(slices.Compact(slices.Clone(ids))) != len(ids) {
		t.Errorf("ids not unique: %v", ids)
	}
	for _, id := range ids {
		if !ValidID(id) || len(id) > 10 {
			t.Errorf("bad id %q", id)
		}
	}
}

func TestConcurrentFilers(t *testing.T) {
	isolate(t)
	var wg sync.WaitGroup
	ids := make([]string, 20)
	errs := make([]error, 20)
	for i := range 20 {
		wg.Go(func() {
			q, err := File(proj, draft(), t0)
			ids[i], errs[i] = q.ID, err
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	qs, bad := List(proj)
	if len(bad) != 0 || len(qs) != 20 {
		t.Errorf("listed %d, bad %v", len(qs), bad)
	}
}

func TestConcurrentAnswerAndWithdraw(t *testing.T) {
	isolate(t)
	q, err := File(proj, draft(), t0)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var aerr, werr error
	wg.Go(func() { _, aerr = AnswerQuestion(proj, q.ID, 2, "", "terminal", t0.Add(time.Minute)) })
	wg.Go(func() { _, werr = Withdraw(proj, q.ID, "moot", t0.Add(time.Minute)) })
	wg.Wait()
	if (aerr == nil) == (werr == nil) {
		t.Fatalf("exactly one must win: answer %v, withdraw %v", aerr, werr)
	}
	got, _ := Load(proj, q.ID)
	if (aerr == nil && got.State != StateAnswered) || (werr == nil && got.State != StateWithdrawn) {
		t.Errorf("state %s after answer %v withdraw %v", got.State, aerr, werr)
	}
}

func TestListSkipsAndNamesBadFiles(t *testing.T) {
	dir := isolate(t)
	q, err := File(proj, draft(), t0)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"zzz-bad.json":   "{not json",
		"0000001.json":   `{"v":1,"id":"0000002","project":"` + proj + `","title":"x","state":"open"}`,
		"0000003.json":   `{"v":2,"id":"0000003","project":"` + proj + `","title":"x","state":"open"}`,
		".q-1.tmp":       "partial",
		"notes.txt":      "ignored",
		"0000004.json":   `{"v":1,"id":"0000004","project":"other","title":"x","state":"open"}`,
		"0000005.json":   `{"v":1,"id":"0000005","project":"` + proj + `","title":"x","state":"lost"}`,
		"Bad_Name!.json": `{}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	qs, bad := List(proj)
	if len(qs) != 1 || qs[0].ID != q.ID {
		t.Errorf("listed %v", qs)
	}
	joined := errors.Join(bad...).Error()
	for _, name := range []string{"zzz-bad.json", "0000001.json", "0000003.json", "0000004.json", "0000005.json", "Bad_Name!.json"} {
		if !strings.Contains(joined, name) {
			t.Errorf("bad file %s not named in %q", name, joined)
		}
	}
	if strings.Contains(joined, "notes.txt") || strings.Contains(joined, ".tmp") {
		t.Errorf("named a file that is not a question: %q", joined)
	}
}

func TestListMissingFolder(t *testing.T) {
	isolate(t)
	qs, bad := List(proj)
	if len(qs) != 0 || len(bad) != 0 {
		t.Errorf("%v %v", qs, bad)
	}
}

func TestBadIDsAndProjects(t *testing.T) {
	isolate(t)
	for _, id := range []string{"", "../x", "a/b", "A1", "a b", ".", "..", "x\x00", strings.Repeat("a", 33), "-a"} {
		if ValidID(id) {
			t.Errorf("ValidID(%q)", id)
		}
		if _, err := Load(proj, id); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("Load(%q): %v", id, err)
		}
		if _, err := AnswerQuestion(proj, id, 1, "", "terminal", t0); err == nil {
			t.Errorf("Answer(%q) accepted", id)
		}
	}
	for _, p := range []string{"", ".", "..", "a/b", "x\x00"} {
		if _, err := File(p, draft(), t0); err == nil {
			t.Errorf("File in project %q accepted", p)
		}
	}
	if _, err := Load(proj, "0000009"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestValidate(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n+1) }
	opts := func(n int) []Option {
		o := make([]Option, n)
		for i := range o {
			o[i] = Option{Text: "o"}
		}
		return o
	}
	for _, tc := range []struct {
		field string
		edit  func(*Draft)
	}{
		{"title", func(d *Draft) { d.Title = "" }},
		{"title", func(d *Draft) { d.Title = "  " }},
		{"title", func(d *Draft) { d.Title = "two\nlines" }},
		{"title", func(d *Draft) { d.Title = long(policy.QuestionTitleMax) }},
		{"title", func(d *Draft) { d.Title = "bad \xff utf8" }},
		{"context", func(d *Draft) { d.Context = long(policy.QuestionContextMax) }},
		{"options", func(d *Draft) { d.Options = opts(policy.QuestionMaxOptions + 1) }},
		{"options[2]", func(d *Draft) { d.Options[1].Text = "" }},
		{"options[1]", func(d *Draft) { d.Options[0].Text = long(policy.QuestionOptionMax) }},
		{"pick", func(d *Draft) { d.Pick = 3 }},
		{"pick", func(d *Draft) { d.Pick = -1 }},
		{"pick", func(d *Draft) { d.Options = nil }},
		{"pick_reason", func(d *Draft) { d.PickReason = long(policy.QuestionReasonMax) }},
		{"blocks", func(d *Draft) { d.Blocks = long(policy.QuestionBlocksMax) }},
		{"link", func(d *Draft) { d.Link = long(policy.QuestionLinkMax) }},
		{"issue", func(d *Draft) { d.Issue = long(policy.QuestionIssueMax) }},
	} {
		d := draft()
		d.Options = slices.Clone(d.Options)
		tc.edit(&d)
		err := d.Validate()
		if err == nil || !strings.HasPrefix(err.Error(), tc.field+":") {
			t.Errorf("%s: %v", tc.field, err)
		}
	}
	d := draft()
	d.Options, d.Pick = nil, 0
	if err := d.Validate(); err != nil {
		t.Errorf("free-text question: %v", err)
	}
	d = draft()
	d.Options = opts(policy.QuestionMaxOptions)
	if err := d.Validate(); err != nil {
		t.Errorf("max options: %v", err)
	}
}

func TestParseDraft(t *testing.T) {
	d, err := ParseDraft(strings.NewReader(`{"title":"T","options":[{"text":"a"}],"pick":1}`))
	if err != nil || d.Title != "T" || len(d.Options) != 1 {
		t.Errorf("%+v %v", d, err)
	}
	for _, in := range []string{
		`{"title":"T","state":"answered"}`,
		`{"title":"T","id":"x"}`,
		`{"title":"T"} {"title":"U"}`,
		`[]`,
		``,
		`{"title":"T","pick":"1"}`,
	} {
		if _, err := ParseDraft(strings.NewReader(in)); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}

func TestAnswerStates(t *testing.T) {
	isolate(t)
	withOpts, _ := File(proj, draft(), t0)
	free := draft()
	free.Options, free.Pick = nil, 0
	noOpts, _ := File(proj, free, t0)

	for _, tc := range []struct {
		name   string
		id     string
		choice int
		note   string
		ok     bool
	}{
		{"nothing", withOpts.ID, 0, "", false},
		{"choice over", withOpts.ID, 3, "", false},
		{"choice negative", withOpts.ID, -1, "", false},
		{"note too long", withOpts.ID, 1, strings.Repeat("n", policy.QuestionNoteMax+1), false},
		{"choice on free text", noOpts.ID, 1, "x", false},
		{"free text without note", noOpts.ID, 0, "", false},
		{"missing", "0000009", 1, "", false},
	} {
		if _, err := AnswerQuestion(proj, tc.id, tc.choice, tc.note, "terminal", t0); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
	got, err := AnswerQuestion(proj, withOpts.ID, 2, "go", "terminal", t0.Add(90*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateAnswered || got.Answer == nil || got.Answer.Choice != 2 || got.Answer.Note != "go" ||
		got.Answer.Via != "terminal" || !got.AnsweredAt.Equal(t0.Add(90*time.Second)) {
		t.Errorf("answered %+v", got)
	}
	if _, err := AnswerQuestion(proj, noOpts.ID, 0, "free answer", "page", t0); err != nil {
		t.Errorf("free text: %v", err)
	}
	// Answered and withdrawn questions are refused, saying their state.
	var se *StateError
	if _, err := AnswerQuestion(proj, withOpts.ID, 1, "", "terminal", t0); !errors.As(err, &se) || se.State != StateAnswered {
		t.Errorf("answer twice: %v", err)
	}
	if _, err := Withdraw(proj, withOpts.ID, "moot", t0); !errors.As(err, &se) || se.State != StateAnswered {
		t.Errorf("withdraw answered: %v", err)
	}
	third, _ := File(proj, draft(), t0)
	if _, err := Withdraw(proj, third.ID, "", t0); err == nil {
		t.Error("withdraw without a reason accepted")
	}
	w, err := Withdraw(proj, third.ID, "no longer matters", t0.Add(time.Minute))
	if err != nil || w.State != StateWithdrawn || w.WithdrawnReason != "no longer matters" || !w.WithdrawnAt.Equal(t0.Add(time.Minute)) {
		t.Errorf("withdraw %+v %v", w, err)
	}
	if _, err := AnswerQuestion(proj, third.ID, 1, "", "terminal", t0); !errors.As(err, &se) || se.State != StateWithdrawn ||
		!strings.Contains(err.Error(), "withdrawn") {
		t.Errorf("answer withdrawn: %v", err)
	}
	if _, err := Withdraw(proj, third.ID, "again", t0); !errors.As(err, &se) {
		t.Errorf("withdraw twice: %v", err)
	}
	if _, err := Withdraw(proj, "0000009", "x", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("withdraw missing: %v", err)
	}
}

func TestSortOpen(t *testing.T) {
	mk := func(id string, blocking bool, at time.Duration) Question {
		return Question{ID: id, Blocking: blocking, Created: t0.Add(at)}
	}
	qs := []Question{mk("a", false, 0), mk("b", true, 2*time.Minute), mk("c", false, -time.Minute), mk("d", true, time.Minute)}
	Sort(qs)
	var ids []string
	for _, q := range qs {
		ids = append(ids, q.ID)
	}
	if strings.Join(ids, ",") != "d,b,c,a" {
		t.Errorf("order %v", ids)
	}
}

func TestReadRefusesLink(t *testing.T) {
	dir := isolate(t)
	q, _ := File(proj, draft(), t0)
	target := filepath.Join(dir, q.ID+".json")
	link := filepath.Join(dir, "0000009.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(proj, "0000009"); err == nil {
		t.Error("followed a link")
	}
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second: "0s", 0: "0s", 59 * time.Second: "59s", 3 * time.Minute: "3m",
		90 * time.Minute: "1h", 47 * time.Hour: "47h", 49 * time.Hour: "2d",
	} {
		if got := Age(d); got != want {
			t.Errorf("Age(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestListNamesFIFOWithoutBlocking(t *testing.T) {
	dir := isolate(t)
	if _, err := File(proj, draft(), t0); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "0000009.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var qs []Question
	var bad []error
	go func() { qs, bad = List(proj); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("List blocked on a named pipe")
	}
	if len(qs) != 1 || len(bad) != 1 || !strings.Contains(bad[0].Error(), "0000009.json") {
		t.Errorf("listed %d, bad %v", len(qs), bad)
	}
}

func TestStoreRefusesLinkedFolder(t *testing.T) {
	dir := isolate(t)
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := File(proj, draft(), t0); err == nil {
		t.Error("filed through a linked folder")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("wrote into the link's target: %v", entries)
	}
}

func TestReadValidatesStoredQuestion(t *testing.T) {
	dir := isolate(t)
	base := `"id":"0000009","project":"` + proj + `","created":"2026-12-03T10:00:00Z","title":"T","options":[{"text":"a"}]`
	for name, body := range map[string]string{
		"no version":            `{` + base + `,"state":"open"}`,
		"empty title":           `{"v":1,` + strings.Replace(base, `"title":"T"`, `"title":""`, 1) + `,"state":"open"}`,
		"no created":            `{"v":1,` + strings.Replace(base, `"created":"2026-12-03T10:00:00Z",`, ``, 1) + `,"state":"open"}`,
		"answered, no answer":   `{"v":1,` + base + `,"state":"answered","answered_at":"2026-12-03T10:01:00Z"}`,
		"answered, no time":     `{"v":1,` + base + `,"state":"answered","answer":{"choice":1,"via":"terminal"}}`,
		"answer choice over":    `{"v":1,` + base + `,"state":"answered","answered_at":"2026-12-03T10:01:00Z","answer":{"choice":2,"via":"terminal"}}`,
		"withdrawn, no time":    `{"v":1,` + base + `,"state":"withdrawn","withdrawn_reason":"x"}`,
		"open with an answer":   `{"v":1,` + base + `,"state":"open","answer":{"choice":1,"via":"terminal"}}`,
		"pick over":             `{"v":1,` + base + `,"pick":2,"state":"open"}`,
		"trailing second value": `{"v":1,` + base + `,"state":"open"} {}`,
	} {
		path := filepath.Join(dir, "0000009.json")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(proj, "0000009"); err == nil {
			t.Errorf("%s: read as valid", name)
		}
	}
	ok := `{"v":1,` + base + `,"state":"answered","answered_at":"2026-12-03T10:01:00Z","answer":{"choice":1,"via":"terminal"}}`
	if err := os.WriteFile(filepath.Join(dir, "0000009.json"), []byte(ok), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(proj, "0000009"); err != nil {
		t.Errorf("valid answered question: %v", err)
	}
}

func TestParseDraftRawBytes(t *testing.T) {
	if _, err := ParseDraft(strings.NewReader("{\"title\":\"bad \xff byte\"}")); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("invalid UTF-8: %v", err)
	}
	big := `{"title":"T"}` + strings.Repeat(" ", MaxFile) + `{}`
	if _, err := ParseDraft(strings.NewReader(big)); err == nil || !strings.Contains(err.Error(), "over") {
		t.Errorf("oversized: %v", err)
	}
}

func TestValidateLink(t *testing.T) {
	d := draft()
	d.Link = "https://example.com/\x1b[2J"
	if err := d.Validate(); err == nil || !strings.HasPrefix(err.Error(), "link:") {
		t.Errorf("control character in link: %v", err)
	}
	d.Link = "   "
	if d.HasLink() {
		t.Error("blank link counts as a link")
	}
	d.Link = " https://example.com "
	if !d.HasLink() {
		t.Error("link not seen")
	}
}
