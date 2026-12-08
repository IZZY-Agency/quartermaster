package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// pageAgterm is agterm as the question list's page sees it: the
// coordinator's tab (with its main pane), the page rows under it, the
// coordinator pane's mailbox; it records every call, and fails or hangs on
// a call that starts with fail or hang.
type pageAgterm struct {
	calls  []string
	rows   map[string]pageRowState
	tabs   map[string][]string // tab id -> its pane ids, the main one first
	mail   []pageMail
	status map[string]string
	info   map[string]string
	fail   string
	hang   string
	n, m   int
	panels map[string]string // tab id -> the page file it shows as a panel
}

type pageRowState struct{ parent, file, name string }

type pageMail struct{ id, to, body string }

func newPageAgterm() *pageAgterm {
	return &pageAgterm{rows: map[string]pageRowState{}, tabs: map[string][]string{"TAB-C": {"PANE-C"}}, status: map[string]string{}, info: map[string]string{}}
}

// send leaves body in the mailbox of to.
func (a *pageAgterm) send(to, body string) {
	a.m++
	a.mail = append(a.mail, pageMail{fmt.Sprintf("m%d", a.m), to, body})
}

func (a *pageAgterm) run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	j := strings.Join(args, " ")
	a.calls = append(a.calls, j)
	if a.hang != "" && strings.HasPrefix(j, a.hang) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if a.fail != "" && strings.HasPrefix(j, a.fail) {
		return nil, errors.New("agtermctl: connect failed")
	}
	ok := func(v any) ([]byte, error) {
		b, _ := json.Marshal(map[string]any{"ok": true, "result": v})
		return b, nil
	}
	flagOf := func(name string) string {
		for i, s := range args {
			if s == name && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	target := flagOf("--target")
	switch {
	case j == "window list --json":
		return nil, errors.New("no window list")
	case strings.HasPrefix(j, "tree"):
		var ss []map[string]any
		for id, panes := range a.tabs {
			var sf []map[string]any
			for i, pane := range panes {
				kind := "left"
				if i > 0 {
					kind = "right"
				}
				sf = append(sf, map[string]any{"kind": kind, "paneID": pane})
			}
			node := map[string]any{"id": id, "name": "coord", "surfaces": sf}
			if f, ok := a.panels[id]; ok {
				node["htmlOverlays"] = []map[string]any{{"file": f}}
			}
			ss = append(ss, node)
		}
		for id, r := range a.rows {
			ss = append(ss, map[string]any{"id": id, "name": r.name, "parent": r.parent, "content": "page", "htmlOverlays": []map[string]any{{"file": r.file}}})
		}
		return ok(map[string]any{"tree": map[string]any{"workspaces": []map[string]any{{"id": "W", "name": "w", "sessions": ss}}}})
	case strings.HasPrefix(j, "session overlay open") && strings.Contains(j, "--companion"):
		a.n++
		id := fmt.Sprintf("ROW-%d", a.n)
		a.rows[id] = pageRowState{target, flagOf("--html"), filepath.Base(flagOf("--html"))}
		return ok(map[string]any{"id": id, "parent": target})
	case strings.HasPrefix(j, "session rename"):
		r := a.rows[target]
		r.name = args[2]
		a.rows[target] = r
	case strings.HasPrefix(j, "session close"):
		delete(a.rows, target)
	case strings.HasPrefix(j, "session status"):
		a.status[target] = args[2]
	case strings.HasPrefix(j, "session info"):
		a.info[target] = args[2]
	case strings.HasPrefix(j, "msg read"):
		ms := []map[string]any{}
		for _, m := range a.mail {
			if m.to == flagOf("--as") && len(ms) < 32 {
				ms = append(ms, map[string]any{"id": m.id, "body": m.body})
			}
		}
		return ok(map[string]any{"messages": ms})
	case strings.HasPrefix(j, "msg ack"):
		for _, id := range args[2:] {
			if id == "--as" {
				break
			}
			a.mail = slices.DeleteFunc(a.mail, func(m pageMail) bool { return m.id == id })
		}
	}
	return ok(map[string]any{})
}

// acted is the calls that change something.
func (a *pageAgterm) acted() []string {
	var out []string
	for _, c := range a.calls {
		if !strings.HasPrefix(c, "tree") && !strings.HasPrefix(c, "window list") {
			out = append(out, c)
		}
	}
	return out
}

// pageProject is questionProject with an agterm coordinator tab, and a fake
// agterm in place of agtermctl.
func pageProject(t *testing.T) (string, *pageAgterm) {
	t.Helper()
	id := questionProject(t)
	p, _, err := up.LoadID(id)
	if err != nil {
		t.Fatal(err)
	}
	p.Coordinator = up.Session{ID: "claude-c", Name: "coord"}
	p.Sessions = map[string]launch.SessionRef{"claude-c": {Launcher: "agterm", ID: "TAB-C", Name: "coord"}}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGT_SOCKET", "")
	t.Setenv("AGTERM_SOCKET", "")
	fake := newPageAgterm()
	old := upAgtermCtl
	upAgtermCtl = launch.Agterm{Bin: "agtermctl", Run: fake.run}
	t.Cleanup(func() { upAgtermCtl = old })
	return id, fake
}

func runCmd(t *testing.T, f func([]string, *bytes.Buffer, *bytes.Buffer) int, args ...string) (int, string, string) {
	t.Helper()
	var o, e bytes.Buffer
	code := f(args, &o, &e)
	return code, o.String(), e.String()
}

func runQ(args []string, o, e *bytes.Buffer) int { return runQuestions(args, o, e) }
func runA(args []string, o, e *bytes.Buffer) int { return runAnswer(args, o, e) }
func runK(args []string, o, e *bytes.Buffer) int { return runAsk(args, o, e) }

func noJev(t *testing.T) {
	t.Helper()
	old := askJev
	askJev = func() (askDeps, error) { return askDeps{}, nil }
	t.Cleanup(func() { askJev = old })
}

func pageFile(t *testing.T, proj string) string {
	t.Helper()
	dir, err := questions.Dir(proj)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "page", "questions.html")
}

// The row's whole life: made under the coordinator at the first question,
// its count kept, marked only while a blocking question is open, a notice
// for a blocking question, closed at none; the row is never selected.
func TestQuestionsRowLifecycle(t *testing.T) {
	proj, fake := pageProject(t)
	noJev(t)

	if code, _, e := runCmd(t, runK, askFile(t, `{"title":"first","options":[{"text":"a"},{"text":"b"}],"pick":1}`)); code != 0 {
		t.Fatalf("ask: %d %s", code, e)
	}
	if len(fake.rows) != 1 || fake.rows["ROW-1"].parent != "TAB-C" || fake.rows["ROW-1"].name != "Questions" {
		t.Fatalf("rows %v, want one under the coordinator", fake.rows)
	}
	if fake.info["ROW-1"] != "1 open" || fake.status["ROW-1"] != "idle" {
		t.Errorf("info %q status %q", fake.info["ROW-1"], fake.status["ROW-1"])
	}
	page, err := os.ReadFile(pageFile(t, proj))
	if err != nil || !strings.Contains(string(page), `"coord":"TAB-C:PANE-C"`) || !strings.Contains(string(page), `"title":"first"`) {
		t.Fatalf("page: %v\n%.300s", err, page)
	}
	// agterm lets the page read the folder it is opened with: that folder
	// holds the page alone, never a question file.
	entries, err := os.ReadDir(filepath.Dir(pageFile(t, proj)))
	if err != nil || len(entries) != 1 || entries[0].Name() != "questions.html" {
		t.Errorf("the page's folder holds %v, %v; want the page alone", entries, err)
	}
	if !strings.Contains(strings.Join(fake.calls, "\n"), "--cwd "+filepath.Dir(pageFile(t, proj))+" --companion") {
		t.Errorf("the row is not opened with the page's folder:\n%s", strings.Join(fake.calls, "\n"))
	}
	acted := strings.Join(fake.acted(), "\n")
	for _, want := range []string{"session rename Questions --target ROW-1", "--companion --js --target TAB-C"} {
		if !strings.Contains(acted, want) {
			t.Errorf("calls lack %q:\n%s", want, acted)
		}
	}
	if strings.Contains(acted, "notify") {
		t.Error("a question that does not block sent a notice")
	}

	fake.calls = nil
	if code, _, e := runCmd(t, runK, askFile(t, `{"title":"second","blocking":true,"options":[]}`)); code != 0 {
		t.Fatalf("ask: %d %s", code, e)
	}
	if len(fake.rows) != 1 || fake.info["ROW-1"] != "2 open, 1 blocking" || fake.status["ROW-1"] != "blocked" {
		t.Errorf("rows %v info %q status %q", fake.rows, fake.info["ROW-1"], fake.status["ROW-1"])
	}
	acted = strings.Join(fake.acted(), "\n")
	if !strings.Contains(acted, "session overlay reload --target ROW-1") || strings.Count(acted, "notify ") != 1 {
		t.Errorf("want a reload and one notice:\n%s", acted)
	}
	for _, c := range fake.calls {
		if strings.Contains(c, "select") || strings.Contains(c, "--follow") || strings.Contains(c, "focus") {
			t.Errorf("a call selects: %q", c)
		}
	}

	qs, _ := questions.List(proj)
	questions.Sort(qs)
	blocking, other := qs[0], qs[1]
	if code, _, e := runCmd(t, runQ, "withdraw", blocking.ID, "--why", "moot"); code != 0 {
		t.Fatalf("withdraw: %d %s", code, e)
	}
	if fake.info["ROW-1"] != "1 open" || fake.status["ROW-1"] != "idle" {
		t.Errorf("after the withdrawal: info %q status %q", fake.info["ROW-1"], fake.status["ROW-1"])
	}
	if code, _, e := runCmd(t, runA, other.ID, "--choice", "2"); code != 0 {
		t.Fatalf("answer: %d %s", code, e)
	}
	if len(fake.rows) != 0 {
		t.Errorf("rows %v after the last answer, want none", fake.rows)
	}
}

// agterm failing, hanging or absent never fails a question command.
func TestQuestionsRowFailureDoesNotFail(t *testing.T) {
	for _, c := range []struct{ fail, hang string }{{fail: "tree"}, {fail: "session overlay open"}, {hang: "tree"}} {
		_, fake := pageProject(t)
		noJev(t)
		fake.fail, fake.hang = c.fail, c.hang
		old := pageTimeout
		pageTimeout = 200 * time.Millisecond
		start := time.Now()
		code, o, e := runCmd(t, runK, askFile(t, `{"title":"q","options":[]}`))
		pageTimeout = old
		if code != 0 || !strings.Contains(o, "filed question") {
			t.Errorf("%+v: exit %d, %s %s", c, code, o, e)
		}
		if !strings.Contains(e, "questions page") || strings.Count(strings.TrimSpace(e), "\n") > 0 {
			t.Errorf("%+v: stderr %q, want one line", c, e)
		}
		if time.Since(start) > 5*time.Second {
			t.Errorf("%+v: took %v", c, time.Since(start))
		}
	}
}

// Without an agterm coordinator nothing calls agterm.
func TestQuestionsNoAgtermNoCalls(t *testing.T) {
	questionProject(t)
	noJev(t)
	fake := newPageAgterm()
	old := upAgtermCtl
	upAgtermCtl = launch.Agterm{Bin: "agtermctl", Run: fake.run}
	defer func() { upAgtermCtl = old }()
	code, _, e := runCmd(t, runK, askFile(t, `{"title":"q","options":[]}`))
	if code != 0 || e != "" || len(fake.calls) != 0 {
		t.Errorf("exit %d, stderr %q, calls %v", code, e, fake.calls)
	}
}

func TestQuestionsCollect(t *testing.T) {
	proj, fake := pageProject(t)
	now := time.Now()
	a := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}, {Text: "y"}}}, now.Add(-time.Hour))
	b := file(t, proj, questions.Draft{Title: "b", Options: []questions.Option{}}, now.Add(-time.Minute))
	c := file(t, proj, questions.Draft{Title: "c", Options: []questions.Option{{Text: "x"}}}, now)
	_, _ = questions.Withdraw(proj, c.ID, "moot", now)
	long := strings.Repeat("n", 5000)
	ans := func(id string, choice int, note string) string {
		return fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":%d,"note":%q}`, proj, id, choice, note)
	}
	const box = "TAB-C:PANE-C"
	for _, m := range []string{
		ans(a.ID, 2, "go"), // taken
		ans(a.ID, 1, ""),   // answered already
		ans(b.ID, 1, ""),   // no options: a choice
		ans(b.ID, 0, long), // a note over the bound
		ans(c.ID, 1, ""),   // withdrawn
		ans("zz9", 1, ""),  // no such question
		ans(a.ID, 7, ""),   // out of range
		fmt.Sprintf(`{"kind":"qm-answer","project":"other-project","question":%q,"choice":1}`, a.ID), // another project's
		fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":1,"x":1}`, proj, a.ID),  // unknown field
		`<script>`,           // not JSON
		ans(b.ID, 0, "free"), // taken
	} {
		fake.send(box, m)
	}
	fake.send("TAB-C:OTHER", ans(b.ID, 0, "not ours")) // another pane's mail stays
	fake.send(box, "hello from another agent")         // not the page's: stays
	fake.send(box, `{"kind":"chat","question":"x"}`)   // not the page's: stays
	code, o, e := runCmd(t, runQ, "collect")
	if code != 0 {
		t.Fatalf("collect: %d %s %s", code, o, e)
	}
	qa, _ := questions.Load(proj, a.ID)
	qb, _ := questions.Load(proj, b.ID)
	if qa.State != questions.StateAnswered || qa.Answer.Choice != 2 || qa.Answer.Note != "go" || qa.Answer.Via != "page" {
		t.Errorf("a: %+v %+v", qa, qa.Answer)
	}
	if qb.State != questions.StateAnswered || qb.Answer.Note != "free" || qb.Answer.Via != "page" {
		t.Errorf("b: %+v %+v", qb, qb.Answer)
	}
	if strings.Count(o, "answered question") != 2 {
		t.Errorf("stdout %q", o)
	}
	if strings.TrimSpace(e) != "qm questions collect: dropped 8 messages that were not valid answers" {
		t.Errorf("stderr %q", e)
	}
	if len(fake.mail) != 4 || fake.mail[0].body != "<script>" || fake.mail[2].body != "hello from another agent" {
		t.Errorf("mail left %+v, want the other pane's and the mail that is not the page's", fake.mail)
	}
	if readRecord(proj, collectedName) == "" {
		t.Error("the collect is not recorded")
	}
	n := 0
	for _, r := range questionRecords(t) {
		if r.Action == "answered" && strings.Contains(r.Detail, `"via":"page"`) {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d answered records via page, want 2", n)
	}
}

// An answer the store cannot take now (its lock held) stays in the mailbox
// for the next collect.
func TestQuestionsCollectKeepsWhatItCannotStore(t *testing.T) {
	proj, fake := pageProject(t)
	q := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}}, time.Now())
	dir, _ := questions.Dir(proj)
	unlock, err := questions.LockFile(context.Background(), filepath.Join(dir, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	fake.send("TAB-C:PANE-C", fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":1}`, proj, q.ID))
	old := pageTimeout
	pageTimeout = 300 * time.Millisecond
	code, _, e := runCmd(t, runQ, "collect")
	pageTimeout = old
	unlock()
	if code != 0 || len(fake.mail) != 1 || !strings.Contains(e, "left in the mailbox") {
		t.Fatalf("exit %d, mail %+v, stderr %q", code, fake.mail, e)
	}
	if code, _, e := runCmd(t, runQ, "collect"); code != 0 || len(fake.mail) != 0 {
		t.Fatalf("second collect: %d %q, mail %+v", code, e, fake.mail)
	}
	if got, _ := questions.Load(proj, q.ID); got.State != questions.StateAnswered {
		t.Errorf("state %s", got.State)
	}
}

// A full batch of other mail hides the page's messages behind it: the
// mailbox is not recorded as read, and collect says so once.
func TestQuestionsCollectHiddenByOtherMail(t *testing.T) {
	const want = "qm questions collect: 32 or more messages of other mail are ahead in the coordinator pane's mailbox; the page's messages behind them wait until those are read\n"
	for _, c := range []struct {
		name  string
		args  []string
		ahead bool // an answer of the page before the other mail
	}{
		{name: "by hand", args: []string{"collect"}},
		{name: "hook", args: []string{"collect", "--hook"}},
		{name: "after an answer taken", args: []string{"collect"}, ahead: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj, fake := pageProject(t)
			t.Setenv("QM_PROJECT_ID", proj)
			t.Setenv("AGT_SESSION_ID", "TAB-C")
			q := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}}, time.Now())
			answer := func(id string) string {
				return fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":1}`, proj, id)
			}
			if c.ahead {
				first := file(t, proj, questions.Draft{Title: "b", Options: []questions.Option{{Text: "x"}}}, time.Now())
				fake.send("TAB-C:PANE-C", answer(first.ID))
			}
			for range 32 {
				fake.send("TAB-C:PANE-C", "hello from another agent")
			}
			fake.send("TAB-C:PANE-C", answer(q.ID))
			code, _, e := runCmd(t, runQ, c.args...)
			if code != 0 || e != want {
				t.Errorf("exit %d, stderr %q", code, e)
			}
			if got := readRecord(proj, collectedName); got != "" {
				t.Errorf("recorded as read at %s", got)
			}
			if got, _ := questions.Load(proj, q.ID); got.State != questions.StateOpen || len(fake.mail) != 33 {
				t.Errorf("state %s, %d messages left", got.State, len(fake.mail))
			}
		})
	}
}

// A collect whose reads run out on a full batch leaves mail unread: the
// mailbox is not recorded as read until a collect reads the rest.
func TestQuestionsCollectOutOfRounds(t *testing.T) {
	proj, fake := pageProject(t)
	for range 31 {
		fake.send("TAB-C:PANE-C", "hello from another agent")
	}
	var last questions.Question
	for range collectRounds + 1 {
		last = file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}}, time.Now())
		fake.send("TAB-C:PANE-C", fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":1}`, proj, last.ID))
	}
	code, o, e := runCmd(t, runQ, "collect")
	if code != 0 || strings.Count(o, "answered question") != collectRounds ||
		e != "qm questions collect: more mail is left in the coordinator pane's mailbox for the next collect\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, o, e)
	}
	if got := readRecord(proj, collectedName); got != "" {
		t.Errorf("recorded as read at %s", got)
	}
	if got, _ := questions.Load(proj, last.ID); got.State != questions.StateOpen || len(fake.mail) != 32 {
		t.Errorf("state %s, %d messages left", got.State, len(fake.mail))
	}
	if code, _, e := runCmd(t, runQ, "collect"); code != 0 || e != "" || len(fake.mail) != 31 {
		t.Fatalf("second collect: %d %q, %d messages left", code, e, len(fake.mail))
	}
	if got, _ := questions.Load(proj, last.ID); got.State != questions.StateAnswered {
		t.Errorf("state %s", got.State)
	}
	if readRecord(proj, collectedName) == "" {
		t.Error("the second collect is not recorded")
	}
}

// Every other reading that ends well is recorded, with nothing said of
// hidden mail.
func TestQuestionsCollectRecordsAReading(t *testing.T) {
	for _, c := range []struct {
		name                   string
		other, answers, broken int
	}{
		{name: "an empty mailbox"},
		{name: "a short batch of other mail", other: 31},
		{name: "a full batch with an answer taken", other: 31, answers: 1},
		{name: "a full batch with a message dropped", other: 31, broken: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj, fake := pageProject(t)
			q := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}}, time.Now())
			for range c.answers {
				fake.send("TAB-C:PANE-C", fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":1}`, proj, q.ID))
			}
			for range c.broken {
				fake.send("TAB-C:PANE-C", `{"kind":"qm-answer","project":"other-project","question":"zz9","choice":1}`)
			}
			for range c.other {
				fake.send("TAB-C:PANE-C", "hello from another agent")
			}
			code, _, e := runCmd(t, runQ, "collect")
			if code != 0 || strings.Contains(e, "other mail") || len(fake.mail) != c.other {
				t.Errorf("exit %d, stderr %q, %d messages left", code, e, len(fake.mail))
			}
			if readRecord(proj, collectedName) == "" {
				t.Error("the collect is not recorded")
			}
		})
	}
}

// The mailbox the page sends to is kept while its pane stays the
// coordinator's (a swap of the panes), and collect reads that one.
func TestQuestionsMailboxKept(t *testing.T) {
	proj, fake := pageProject(t)
	q := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}, Blocks: "w"}, time.Now())
	if code, _, e := runCmd(t, runQ, "rows"); code != 0 {
		t.Fatalf("rows: %s", e)
	}
	fake.tabs["TAB-C"] = []string{"PANE-R", "PANE-C"} // swapped: PANE-C is now the right pane
	file(t, proj, questions.Draft{Title: "b", Options: []questions.Option{}}, time.Now())
	if code, _, e := runCmd(t, runQ, "rows"); code != 0 {
		t.Fatalf("rows: %s", e)
	}
	page, _ := os.ReadFile(pageFile(t, proj))
	if !strings.Contains(string(page), `"coord":"TAB-C:PANE-C"`) {
		t.Errorf("the page's mailbox moved:\n%.200s", page)
	}
	fake.send("TAB-C:PANE-C", fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":1}`, proj, q.ID))
	if code, _, e := runCmd(t, runQ, "collect"); code != 0 || len(fake.mail) != 0 {
		t.Fatalf("collect: %d %q, mail %+v", code, e, fake.mail)
	}
}

// From agterm's message hook, collect acts only for a coordinator's tab, and
// never fails.
func TestQuestionsCollectHook(t *testing.T) {
	proj, fake := pageProject(t)
	q := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{{Text: "x"}}}, time.Now())
	t.Setenv("QM_PROJECT_ID", "")
	t.Setenv("AGT_SESSION_ID", "SOMEONE-ELSE")
	if code, _, e := runCmd(t, runQ, "collect", "--hook"); code != 0 || e != "" || len(fake.calls) != 0 {
		t.Fatalf("another tab's mail: %d %q %v", code, e, fake.calls)
	}
	t.Setenv("AGT_SESSION_ID", "TAB-C")
	fake.send("TAB-C:PANE-C", fmt.Sprintf(`{"kind":"qm-answer","project":%q,"question":%q,"choice":1}`, proj, q.ID))
	if code, _, e := runCmd(t, runQ, "collect", "--hook"); code != 0 {
		t.Fatalf("hook: %d %s", code, e)
	}
	if got, _ := questions.Load(proj, q.ID); got.State != questions.StateAnswered {
		t.Errorf("state %s", got.State)
	}
	fake.fail = "msg read"
	if code, _, _ := runCmd(t, runQ, "collect", "--hook"); code != 0 {
		t.Errorf("a failing agterm failed the hook: %d", code)
	}
}

// qm questions rows makes the row of every project with open questions,
// as after agterm relaunched.
func TestQuestionsRows(t *testing.T) {
	proj, fake := pageProject(t)
	file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{}}, time.Now())
	t.Setenv("QM_PROJECT_ID", "")
	if code, _, e := runCmd(t, runQ, "rows"); code != 0 {
		t.Fatalf("rows: %d %s", code, e)
	}
	if len(fake.rows) != 1 || fake.info["ROW-1"] != "1 open" {
		t.Errorf("rows %v info %v", fake.rows, fake.info)
	}
	if code, _, _ := runCmd(t, runQ, "rows"); code != 0 || len(fake.rows) != 1 {
		t.Errorf("a second run made %d rows", len(fake.rows))
	}
}

// Only qm's own row is qm's: a page row the owner named Questions stays,
// a duplicate of qm's is closed, and a rename that failed does not make a
// second row.
func TestQuestionsRowIsFoundByItsPage(t *testing.T) {
	proj, fake := pageProject(t)
	fake.rows["MINE"] = pageRowState{"TAB-C", "/somewhere/notes.html", "Questions"}
	q := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{}}, time.Now())
	fake.fail = "session rename"
	runCmd(t, runQ, "rows")
	fake.fail = ""
	runCmd(t, runQ, "rows")
	fake.rows["DUP"] = pageRowState{"OUTER", pageFile(t, proj), "Questions"}
	runCmd(t, runQ, "rows")
	ours := 0
	for _, r := range fake.rows {
		if r.file == pageFile(t, proj) {
			ours++
		}
	}
	if ours != 1 {
		t.Errorf("%d rows show the page, want 1: %+v", ours, fake.rows)
	}
	if _, err := questions.Withdraw(proj, q.ID, "moot", time.Now()); err != nil {
		t.Fatal(err)
	}
	runCmd(t, runQ, "rows")
	if len(fake.rows) != 1 || fake.rows["MINE"].file == "" {
		t.Errorf("rows %+v, want only the owner's", fake.rows)
	}
}

// A question file that cannot be read may hold an open question: the row
// stays, and the failure is said.
func TestQuestionsUnreadableKeepsRow(t *testing.T) {
	proj, fake := pageProject(t)
	q := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{}, Blocking: true}, time.Now())
	runCmd(t, runQ, "rows")
	dir, _ := questions.Dir(proj)
	if err := os.WriteFile(filepath.Join(dir, q.ID+".json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, e := runCmd(t, runQ, "rows")
	if len(fake.rows) != 1 || !strings.Contains(e, "could not be read") {
		t.Errorf("rows %+v, stderr %q", fake.rows, e)
	}
}

// The panel opens the page of the project of the folder the shortcut fired
// in, on the session it fired in.
func TestQuestionsPanel(t *testing.T) {
	proj, fake := pageProject(t)
	file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{}}, time.Now())
	p, _, _ := up.LoadID(proj)
	t.Setenv("QM_PROJECT_ID", "")
	oldWD := upWorkDir
	upWorkDir = func() (string, error) { return p.Root, nil }
	defer func() { upWorkDir = oldWD }()
	t.Setenv("AGTERM_SESSION_ID", "")
	t.Setenv("AGT_SESSION_ID", "TAB-W")
	if code, _, e := runCmd(t, runQ, "--panel"); code != 0 {
		t.Fatalf("panel: %d %s", code, e)
	}
	want := "session overlay open --html " + pageFile(t, proj) + " --cwd " + filepath.Dir(pageFile(t, proj)) + " --js --size-percent 80 --target TAB-W --json"
	if !strings.Contains(strings.Join(fake.calls, "\n"), want) {
		t.Errorf("calls lack %q:\n%s", want, strings.Join(fake.calls, "\n"))
	}
	t.Setenv("AGT_SESSION_ID", "")
	if code, _, e := runCmd(t, runQ, "--panel"); code == 0 || !strings.Contains(e, "agterm") {
		t.Errorf("outside agterm: %d %q", code, e)
	}
}

// A floating panel showing the page, over a worker's terminal, is reloaded
// with the row and never closed.
func TestQuestionsPanelIsNeverClosed(t *testing.T) {
	proj, fake := pageProject(t)
	q := file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{}}, time.Now())
	runCmd(t, runQ, "rows")
	// A worker's tab showing the page as a panel: no page content.
	fake.tabs["TAB-W"] = []string{"PANE-W"}
	fake.panels = map[string]string{"TAB-W": pageFile(t, proj)}
	fake.calls = nil
	if _, err := questions.Withdraw(proj, q.ID, "moot", time.Now()); err != nil {
		t.Fatal(err)
	}
	runCmd(t, runQ, "rows")
	acted := strings.Join(fake.acted(), "\n")
	if strings.Contains(acted, "session close --target TAB-W") || !strings.Contains(acted, "session overlay reload --target TAB-W") {
		t.Errorf("calls:\n%s", acted)
	}
}

// With a question file unread, the counts may be short: the attention mark
// stays as it was.
func TestQuestionsUnreadKeepsAttention(t *testing.T) {
	proj, fake := pageProject(t)
	q := file(t, proj, questions.Draft{Title: "blocks", Options: []questions.Option{}, Blocking: true}, time.Now())
	file(t, proj, questions.Draft{Title: "other", Options: []questions.Option{}}, time.Now())
	runCmd(t, runQ, "rows")
	dir, _ := questions.Dir(proj)
	if err := os.WriteFile(filepath.Join(dir, q.ID+".json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCmd(t, runQ, "rows")
	if fake.status["ROW-1"] != "blocked" || fake.info["ROW-1"] != "1 open, some unread" {
		t.Errorf("status %q info %q", fake.status["ROW-1"], fake.info["ROW-1"])
	}
}

// A record that is a named pipe is never waited on.
func TestQuestionsRecordPipeDoesNotHang(t *testing.T) {
	proj, _ := pageProject(t)
	dir, err := questions.EnsureDir(proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, mailboxName), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- recordedMailbox(proj) }()
	select {
	case got := <-done:
		if got != "" {
			t.Errorf("read %q from a pipe", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reading the record waited on a pipe")
	}
}

// agterm out of reach fails neither the panel nor collect.
func TestQuestionsPanelAndCollectNeverFailOnAgterm(t *testing.T) {
	proj, fake := pageProject(t)
	p, _, _ := up.LoadID(proj)
	file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{}}, time.Now())
	fake.fail = "window list"
	fake.hang = ""
	swap(t, &upWorkDir, func() (string, error) { return p.Root, nil })
	t.Setenv("AGT_SESSION_ID", "TAB-W")
	fake.fail = "session overlay open"
	if code, _, e := runCmd(t, runQ, "--panel"); code != 0 || !strings.Contains(e, "qm answer") {
		t.Errorf("panel: %d %q", code, e)
	}
	fake.fail = "msg read"
	if code, _, e := runCmd(t, runQ, "collect"); code != 0 || !strings.Contains(e, "qm questions collect") {
		t.Errorf("collect: %d %q", code, e)
	}
}

// A row agterm restored at launch (its page file already shown, stale info)
// is reused and brought up to date: no second row.
func TestQuestionsRowsReuseRestoredRow(t *testing.T) {
	proj, fake := pageProject(t)
	file(t, proj, questions.Draft{Title: "a", Options: []questions.Option{}}, time.Now())
	if code, _, e := runCmd(t, runQ, "rows"); code != 0 {
		t.Fatalf("rows: %d %s", code, e)
	}
	// Simulate the relaunch: the same row is still there, its info lost.
	fake.info["ROW-1"] = ""
	t.Setenv("QM_PROJECT_ID", "")
	if code, _, e := runCmd(t, runQ, "rows"); code != 0 {
		t.Fatalf("rows: %d %s", code, e)
	}
	if len(fake.rows) != 1 || fake.info["ROW-1"] != "1 open" {
		t.Errorf("rows %+v info %v, want the one row updated", fake.rows, fake.info)
	}
}
