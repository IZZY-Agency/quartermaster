package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/askgate"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/privacy"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/typesafe"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// questionProject records a qm up project in a hermetic state folder and
// points QM_PROJECT_ID at it; it returns the project's id.
func questionProject(t *testing.T) string {
	t.Helper()
	routeHermetic(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := up.Project{ID: up.ProjectID(root), Root: root, Workspace: "demo", Launcher: "agterm", Created: time.Now().UTC()}
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QM_PROJECT_ID", p.ID)
	return p.ID
}

// fakeJevFile writes a QM_FAKE_JEV fixture with these answers and points
// QM_FAKE_JEV at it.
func fakeJevFile(t *testing.T, nouls map[string]float64) {
	t.Helper()
	f := map[string]map[string]float64{}
	for id, n := range nouls {
		f[id] = map[string]float64{"noul": n}
	}
	b, _ := json.Marshal(f)
	path := filepath.Join(t.TempDir(), "jev.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QM_FAKE_JEV", path)
}

// askFile writes a question file and returns its path.
func askFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// retryQuestion is a hand-written question with every field the coordinator
// sets.
var retryQuestion = func() string {
	b, err := os.ReadFile("testdata/question-retry.json")
	if err != nil {
		panic(err)
	}
	return string(b)
}()

// questionRecords are the decision log's question records.
func questionRecords(t *testing.T) []route.Record {
	t.Helper()
	recs, err := declog.Read(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var out []route.Record
	for _, r := range recs {
		if r.Kind == "question" {
			out = append(out, r)
		}
	}
	return out
}

func detail(t *testing.T, r route.Record) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(r.Detail), &m); err != nil {
		t.Fatalf("detail %q: %v", r.Detail, err)
	}
	return m
}

func TestAskJevOffFiles(t *testing.T) {
	proj := questionProject(t)
	code, out, errOut := runQM("ask", askFile(t, retryQuestion))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	qs, bad := questions.List(proj)
	if len(qs) != 1 || len(bad) != 0 {
		t.Fatalf("stored %v %v", qs, bad)
	}
	if !strings.Contains(out, qs[0].ID) || !strings.Contains(out, "qm questions") {
		t.Errorf("output %q", out)
	}
	recs := questionRecords(t)
	if len(recs) != 1 || recs[0].Action != "filed" || recs[0].Name != qs[0].ID || recs[0].UpProject != proj {
		t.Fatalf("records %+v", recs)
	}
	if d := detail(t, recs[0]); d["gate"] != "off" {
		t.Errorf("detail %v", d)
	}
	if strings.Contains(recs[0].Detail, "retry") || strings.Contains(recs[0].Detail, "importer") {
		t.Errorf("question text in the log: %s", recs[0].Detail)
	}
}

func TestAskGateRefuses(t *testing.T) {
	proj := questionProject(t)
	fakeJevFile(t, map[string]float64{"answerable_from_context": 0.9, "cheap_to_undo": 0.9, "product_ruling": 0.1, "about_looks": 0.1})
	code, _, errOut := runQM("ask", askFile(t, retryQuestion))
	if code != 1 || !strings.Contains(errOut, askgate.Reason) {
		t.Fatalf("exit %d: %q", code, errOut)
	}
	if qs, _ := questions.List(proj); len(qs) != 0 {
		t.Errorf("stored a refused question: %v", qs)
	}
	recs := questionRecords(t)
	if len(recs) != 1 || recs[0].Action != "refused-gate" {
		t.Fatalf("records %+v", recs)
	}
	if d := detail(t, recs[0]); d["answerable"] != 0.9 || d["cheap"] != 0.9 || d["ruling"] != 0.1 {
		t.Errorf("detail %v", d)
	}
}

func TestAskGateLetsThrough(t *testing.T) {
	proj := questionProject(t)
	fakeJevFile(t, map[string]float64{"answerable_from_context": 0.9, "cheap_to_undo": 0.9, "product_ruling": 0.8, "about_looks": 0.5})
	if code, _, errOut := runQM("ask", askFile(t, retryQuestion)); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if qs, _ := questions.List(proj); len(qs) != 1 {
		t.Errorf("stored %v", qs)
	}
	recs := questionRecords(t)
	if d := detail(t, recs[0]); recs[0].Action != "filed" || d["gate"] != "jev" || d["ruling"] != 0.8 || d["visual"] != 0.5 {
		t.Errorf("record %+v", recs[0])
	}
}

func TestAskFailingJevLetsThrough(t *testing.T) {
	proj := questionProject(t)
	// A fixture without the answers fails every call, as Jev failing does.
	fakeJevFile(t, map[string]float64{})
	code, _, errOut := runQM("ask", askFile(t, retryQuestion))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if qs, _ := questions.List(proj); len(qs) != 1 {
		t.Errorf("stored %v", qs)
	}
	if !strings.Contains(errOut, "the gate could not judge") {
		t.Errorf("stderr %q", errOut)
	}
	recs, _ := declog.Read(time.Time{})
	var errs, filed int
	for _, r := range recs {
		if r.Kind == "error" && r.Rule == "ask" {
			errs++
		}
		if r.Kind == "question" && r.Action == "filed" && detail(t, r)["gate"] == "error" {
			filed++
		}
	}
	if errs != 1 || filed != 1 {
		t.Errorf("records %+v", recs)
	}
}

func TestAskPrivateTextStaysLocal(t *testing.T) {
	proj := questionProject(t)
	ask := &countingAsker{}
	old := askJev
	askJev = func() (askDeps, error) { return askDeps{ask: ask, gate: localGate{}, mode: "on"}, nil }
	t.Cleanup(func() { askJev = old })
	if code, _, errOut := runQM("ask", askFile(t, retryQuestion)); code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if ask.calls != 0 {
		t.Errorf("Jev asked %d times", ask.calls)
	}
	if qs, _ := questions.List(proj); len(qs) != 1 {
		t.Errorf("stored %v", qs)
	}
	if d := detail(t, questionRecords(t)[0]); d["gate"] != "local" {
		t.Errorf("detail %v", d)
	}
}

type countingAsker struct{ calls int }

func (c *countingAsker) Ask(context.Context, any, map[string]typesafe.Question) (map[string]typesafe.Answer, error) {
	c.calls++
	return nil, nil
}

type localGate struct{}

func (localGate) Gate(context.Context, string) (privacy.Result, error) {
	return privacy.Result{Local: true, Reason: "test"}, nil
}

// ruleMode writes a config that sets the ask-gate rule to mode.
func ruleMode(t *testing.T, mode string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "quartermaster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"rules":{"ask-gate":"`+mode+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAskRuleModes(t *testing.T) {
	refuse := map[string]float64{"answerable_from_context": 0.9, "cheap_to_undo": 0.9, "product_ruling": 0.1, "about_looks": 0.9}
	for _, tc := range []struct {
		mode, gate, would string
	}{
		{"off", "rule-off", ""},
		{"note", "jev", "gate"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			proj := questionProject(t)
			ruleMode(t, tc.mode)
			fakeJevFile(t, refuse)
			if code, _, errOut := runQM("ask", askFile(t, retryQuestion)); code != 0 {
				t.Fatalf("exit %d %s", code, errOut)
			}
			if qs, _ := questions.List(proj); len(qs) != 1 {
				t.Fatalf("stored %v", qs)
			}
			d := detail(t, questionRecords(t)[0])
			if d["gate"] != tc.gate || (tc.would != "" && d["would_refuse"] != tc.would) {
				t.Errorf("detail %v", d)
			}
		})
	}
}

func TestAskSetupFailureFiles(t *testing.T) {
	proj := questionProject(t)
	t.Setenv("QM_FAKE_JEV", filepath.Join(t.TempDir(), "missing.json"))
	if code, _, errOut := runQM("ask", askFile(t, retryQuestion)); code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if qs, _ := questions.List(proj); len(qs) != 1 {
		t.Errorf("stored %v", qs)
	}
	if d := detail(t, questionRecords(t)[0]); d["gate"] != "error" {
		t.Errorf("detail %v", d)
	}
}

func TestAskErrorLogHoldsNoText(t *testing.T) {
	questionProject(t)
	old := askJev
	askJev = func() (askDeps, error) {
		return askDeps{ask: &countingAsker{}, gate: quotingGate{}, mode: "on"}, nil
	}
	t.Cleanup(func() { askJev = old })
	if code, _, errOut := runQM("ask", askFile(t, retryQuestion)); code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "quartermaster", "decisions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "retry") || strings.Contains(string(b), "importer") {
		t.Errorf("question text in the log:\n%s", b)
	}
	if !strings.Contains(string(b), `"detail":"privacy gate failed"`) {
		t.Errorf("no error record naming the stage:\n%s", b)
	}
}

type quotingGate struct{}

func (quotingGate) Gate(_ context.Context, text string) (privacy.Result, error) {
	return privacy.Result{}, errors.New("helper failed on: " + text)
}

func TestAskFakeJevMarked(t *testing.T) {
	questionProject(t)
	fakeJevFile(t, map[string]float64{"answerable_from_context": 0.1, "cheap_to_undo": 0.1, "product_ruling": 0.9, "about_looks": 0.1})
	runQM("ask", askFile(t, retryQuestion))
	if d := detail(t, questionRecords(t)[0]); d["fake_jev"] != true {
		t.Errorf("detail %v", d)
	}
}

func TestAskVisual(t *testing.T) {
	looks := `{"title":"Which header layout?","options":[{"text":"left"},{"text":"centred"}],"visual":true}`
	for _, tc := range []struct {
		name  string
		body  string
		nouls map[string]float64 // nil: Jev off
		ok    bool
	}{
		{"marked visual, no link, Jev off", looks, nil, false},
		{"marked visual, blank link", strings.Replace(looks, `"visual":true`, `"visual":true,"link":"  "`, 1), nil, false},
		{"marked visual, with link", strings.Replace(looks, `"visual":true`, `"visual":true,"link":"https://example.com/m"`, 1), nil, true},
		{"Jev says visual", retryQuestion, map[string]float64{"answerable_from_context": 0.1, "cheap_to_undo": 0.1, "product_ruling": 0.9, "about_looks": 0.8}, false},
		{"Jev uncertain", retryQuestion, map[string]float64{"answerable_from_context": 0.1, "cheap_to_undo": 0.1, "product_ruling": 0.9, "about_looks": 0.5}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proj := questionProject(t)
			if tc.nouls != nil {
				fakeJevFile(t, tc.nouls)
			}
			code, _, errOut := runQM("ask", askFile(t, tc.body))
			qs, _ := questions.List(proj)
			recs := questionRecords(t)
			if tc.ok {
				if code != 0 || len(qs) != 1 || len(recs) != 1 {
					t.Fatalf("exit %d, %d stored: %s", code, len(qs), errOut)
				}
				if g := detail(t, recs[0])["gate"]; g == "error" {
					t.Errorf("filed through a failing gate")
				}
				return
			}
			if code != 1 || len(qs) != 0 || !strings.Contains(errOut, "mockups") {
				t.Errorf("exit %d, %d stored: %q", code, len(qs), errOut)
			}
			if len(recs) != 1 || recs[0].Action != "refused-visual" {
				t.Errorf("records %+v", recs)
			}
		})
	}
}

func TestAskBadInput(t *testing.T) {
	questionProject(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ask"}, "usage"},
		{[]string{"ask", "a", "b"}, "usage"},
		{[]string{"ask", "/no/such/file.json"}, "no such file"},
		{[]string{"ask", askFile(t, `{"title":""}`)}, "title: required"},
		{[]string{"ask", askFile(t, `{"title":"T","state":"answered"}`)}, "unknown field"},
		{[]string{"ask", askFile(t, `{"title":"T","options":[{"text":"a"}],"pick":2}`)}, "pick:"},
	} {
		code, _, errOut := runQM(tc.args...)
		if code == 0 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: exit %d %q", tc.args, code, errOut)
		}
	}
}

func TestAskOutsideProject(t *testing.T) {
	routeHermetic(t)
	t.Setenv("QM_PROJECT_ID", "")
	t.Chdir(t.TempDir())
	code, _, errOut := runQM("ask", askFile(t, retryQuestion))
	if code == 0 || !strings.Contains(errOut, "no qm up project") {
		t.Errorf("exit %d %q", code, errOut)
	}
}

// file stores a question directly, filed at the given time.
func file(t *testing.T, proj string, d questions.Draft, at time.Time) questions.Question {
	t.Helper()
	q, err := questions.File(proj, d, at)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestQuestionsList(t *testing.T) {
	proj := questionProject(t)
	now := time.Now()
	old := file(t, proj, questions.Draft{Title: "old one"}, now.Add(-3*time.Hour))
	block := file(t, proj, questions.Draft{Title: "blocking \x1b]0;evil\x07one", Blocking: true}, now.Add(-time.Minute))
	newer := file(t, proj, questions.Draft{Title: "newer one"}, now.Add(-2*time.Minute))
	gone := file(t, proj, questions.Draft{Title: "gone"}, now.Add(-time.Hour))
	if _, err := questions.Withdraw(proj, gone.ID, "moot", now); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runQM("questions")
	if code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], block.ID+" ") || !strings.HasPrefix(lines[1], old.ID+" ") || !strings.HasPrefix(lines[2], newer.ID+" ") {
		t.Fatalf("order:\n%s", out)
	}
	if !strings.Contains(lines[0], " blocking ") || strings.Contains(lines[1], "blocking") || !strings.Contains(lines[1], " 3h ") {
		t.Errorf("lines:\n%s", out)
	}
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("control characters printed: %q", out)
	}
	_, all, _ := runQM("questions", "--all")
	if !strings.Contains(all, gone.ID) || !strings.Contains(all, "withdrawn") {
		t.Errorf("--all:\n%s", all)
	}
	_, js, _ := runQM("questions", "--json")
	var got []questions.Question
	if err := json.Unmarshal([]byte(js), &got); err != nil || len(got) != 3 || got[0].ID != block.ID {
		t.Errorf("--json: %v\n%s", err, js)
	}
	_, js, _ = runQM("questions", "--json", "--all")
	if err := json.Unmarshal([]byte(js), &got); err != nil || len(got) != 4 {
		t.Errorf("--json --all: %v\n%s", err, js)
	}
}

func TestQuestionsEmptyAndBadFile(t *testing.T) {
	proj := questionProject(t)
	code, out, _ := runQM("questions")
	if code != 0 || !strings.Contains(out, "no open questions") {
		t.Errorf("exit %d %q", code, out)
	}
	_, out, _ = runQM("questions", "--json")
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("--json empty: %q", out)
	}
	file(t, proj, questions.Draft{Title: "fine"}, time.Now())
	dir, _ := questions.Dir(proj)
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runQM("questions")
	if code != 1 || !strings.Contains(out, "fine") || !strings.Contains(errOut, "broken.json") {
		t.Errorf("exit %d out %q err %q", code, out, errOut)
	}
}

func TestQuestionsShow(t *testing.T) {
	proj := questionProject(t)
	q := file(t, proj, questions.Draft{
		Title: "Which retry policy?", Context: "line one\nline \x1b[2Jtwo",
		Options: []questions.Option{{Text: "three tries"}, {Text: "five tries"}}, Pick: 1, PickReason: "cheaper",
		Blocks: "worker importer", Blocking: true, Link: "https://example.com/m", Issue: "#1",
	}, time.Now())
	code, out, errOut := runQM("questions", q.ID)
	if code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	for _, want := range []string{q.ID, "Which retry policy?", "line one", "line [2Jtwo", "1. three tries", "2. five tries",
		"pick: 1 (cheaper)", "blocks: worker importer (blocking)", "link: https://example.com/m", "issue: #1", "state: open"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("escape printed: %q", out)
	}
	if _, err := questions.AnswerQuestion(proj, q.ID, 2, "go", "terminal", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, out, _ = runQM("questions", q.ID)
	if !strings.Contains(out, "answer: 2. five tries") || !strings.Contains(out, "note: go") || !strings.Contains(out, "state: answered") {
		t.Errorf("answered show:\n%s", out)
	}
	for _, bad := range []string{"0000009", "../x"} {
		if code, _, errOut := runQM("questions", bad); code == 0 || errOut == "" {
			t.Errorf("%s: exit %d", bad, code)
		}
	}
}

func TestAnswerCommand(t *testing.T) {
	proj := questionProject(t)
	q := file(t, proj, questions.Draft{
		Title: "Which retry policy?", Options: []questions.Option{{Text: "three tries"}, {Text: "five \x1b[31mtries"}}, Pick: 1,
	}, time.Now().Add(-90*time.Second))
	for _, args := range [][]string{
		{"answer"},
		{"answer", q.ID},
		{"answer", q.ID, "--choice", "3"},
		{"answer", q.ID, "--choice", "x"},
		{"answer", "0000009", "--choice", "1"},
		{"answer", "../evil", "--choice", "1"},
	} {
		if code, _, _ := runQM(args...); code == 0 {
			t.Errorf("%v accepted", args)
		}
	}
	code, out, errOut := runQM("answer", q.ID, "--choice", "2", "--note", "and log it")
	if code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if !strings.Contains(out, "2. five [31mtries") || !strings.Contains(out, q.ID) || strings.Contains(out, "\x1b") {
		t.Errorf("output %q", out)
	}
	got, _ := questions.Load(proj, q.ID)
	if got.State != questions.StateAnswered || got.Answer.Choice != 2 || got.Answer.Note != "and log it" || got.Answer.Via != "terminal" {
		t.Errorf("stored %+v", got)
	}
	code, _, errOut = runQM("answer", "--choice", "1", q.ID)
	if code == 0 || !strings.Contains(errOut, "answered") {
		t.Errorf("second answer: exit %d %q", code, errOut)
	}
	recs := questionRecords(t)
	if len(recs) != 1 || recs[0].Action != "answered" {
		t.Fatalf("records %+v", recs)
	}
	d := detail(t, recs[0])
	if s, _ := d["seconds"].(float64); s < 89 || s > 200 || d["pick"] != false || d["choice"] != 2.0 || d["note"] != true {
		t.Errorf("detail %v", d)
	}
	if strings.Contains(recs[0].Detail, "log it") {
		t.Errorf("note in the log: %s", recs[0].Detail)
	}

	free := file(t, proj, questions.Draft{Title: "Anything else?"}, time.Now())
	if code, _, _ := runQM("answer", free.ID, "--choice", "1"); code == 0 {
		t.Error("choice on a free-text question accepted")
	}
	code, out, _ = runQM("answer", free.ID, "--note", "nothing")
	if code != 0 || !strings.Contains(out, "nothing") {
		t.Errorf("note alone: %d %q", code, out)
	}
	picked := file(t, proj, questions.Draft{Title: "Pick?", Options: []questions.Option{{Text: "a"}}, Pick: 1}, time.Now())
	runQM("answer", picked.ID, "--choice", "1")
	recs = questionRecords(t)
	if d := detail(t, recs[len(recs)-1]); d["pick"] != true {
		t.Errorf("pick taken: %v", d)
	}
}

func TestQuestionsWithdraw(t *testing.T) {
	proj := questionProject(t)
	q := file(t, proj, questions.Draft{Title: "moot soon"}, time.Now())
	if code, _, _ := runQM("questions", "withdraw", q.ID); code == 0 {
		t.Error("withdraw without --why accepted")
	}
	code, out, errOut := runQM("questions", "withdraw", q.ID, "--why", "the worker found the answer")
	if code != 0 || !strings.Contains(out, q.ID) {
		t.Fatalf("exit %d %q %q", code, out, errOut)
	}
	got, _ := questions.Load(proj, q.ID)
	if got.State != questions.StateWithdrawn || got.WithdrawnReason != "the worker found the answer" {
		t.Errorf("stored %+v", got)
	}
	code, _, errOut = runQM("questions", "withdraw", q.ID, "--why", "again")
	if code == 0 || !strings.Contains(errOut, "withdrawn") {
		t.Errorf("withdraw twice: %d %q", code, errOut)
	}
	recs := questionRecords(t)
	if len(recs) != 1 || recs[0].Action != "withdrawn" || strings.Contains(recs[0].Detail, "worker found") {
		t.Errorf("records %+v", recs)
	}
}

func TestQuestionCommandsHelp(t *testing.T) {
	routeHermetic(t)
	for _, c := range []string{"ask", "questions", "answer"} {
		code, out, errOut := runQM(c, "-h")
		if code != 0 || !strings.HasPrefix(out, "usage:\n  qm "+c) || errOut != "" {
			t.Errorf("%s -h: exit %d %q %q", c, code, out, errOut)
		}
	}
}
