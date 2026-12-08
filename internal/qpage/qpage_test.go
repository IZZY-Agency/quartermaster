package qpage

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

var update = flag.Bool("update", false, "rewrite the golden page")

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func sample() []questions.Question {
	return []questions.Question{
		{V: 1, ID: "0a1", Project: "p", Created: t0, Title: "Which colour for the badge?", Context: "Two lines\nof context.",
			Options: []questions.Option{{Text: "Red"}, {Text: "Blue"}}, Pick: 2, PickReason: "it matches",
			Blocks: "worker one", Blocking: true, Link: "https://example.com/mockups", Issue: "#7", State: questions.StateOpen},
		{V: 1, ID: "0a2", Project: "p", Created: t0.Add(time.Hour), Title: "What name?", Options: []questions.Option{},
			Link: "javascript:alert(1)", State: questions.StateOpen},
		{V: 1, ID: "0a3", Project: "p", Created: t0, Title: "Answered just now", Options: []questions.Option{{Text: "Yes"}},
			State: questions.StateAnswered, AnsweredAt: t0.Add(2 * time.Hour), Answer: &questions.Answer{Choice: 1, Note: "ok", Via: "page"}},
		{V: 1, ID: "0a4", Project: "p", Created: t0, Title: "Answered long ago", Options: []questions.Option{{Text: "Yes"}},
			State: questions.StateAnswered, AnsweredAt: t0, Answer: &questions.Answer{Choice: 1, Via: "terminal"}},
		{V: 1, ID: "0a5", Project: "p", Created: t0, Title: "Withdrawn", Options: []questions.Option{},
			State: questions.StateWithdrawn, WithdrawnAt: t0, WithdrawnReason: "moot"},
		{V: 1, ID: "0a6", Project: "p", Created: t0, Title: "Set aside to discuss", Options: []questions.Option{{Text: "Now"}, {Text: "Later"}}, Pick: 1,
			State: questions.StateOpen, Discussion: &questions.Discussion{Since: t0.Add(30 * time.Minute), Note: "ask me first", Via: "page"}},
	}
}

func TestItems(t *testing.T) {
	items := Items(sample(), t0.Add(90*time.Minute))
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	if got := strings.Join(ids, ","); got != "0a1,0a2,0a3,0a6" {
		t.Fatalf("items %s, want the open ones and the one answered since", got)
	}
	a, b, c := items[0], items[1], items[2]
	if a.Ref != "#7" || a.Rec == nil || *a.Rec != 1 || a.Link == nil || a.Link.Href != "https://example.com/mockups" {
		t.Errorf("first item %+v", a)
	}
	if b.Ref != "0a2" || b.Rec != nil || b.Link == nil || b.Link.Href != "" || b.Link.Label != "javascript:alert(1)" || b.Opts == nil {
		t.Errorf("second item %+v: a javascript: link must stay text", b)
	}
	if c.Done == nil || c.Done.Choice != 0 || c.Done.Note != "ok" {
		t.Errorf("answered item %+v", c)
	}
	if a.Aside != nil || c.Aside != nil {
		t.Errorf("an item not in discussion has a discussion: %+v %+v", a.Aside, c.Aside)
	}
	if d := items[3].Aside; d == nil || d.Since != "2026-12-01T09:30:00Z" || d.Note != "ask me first" {
		t.Errorf("item in discussion: %+v", d)
	}
	if got := Items(sample(), time.Time{}); len(got) != 3 {
		t.Errorf("with no earlier write, %d items, want the 3 open ones", len(got))
	}
}

func TestRenderGolden(t *testing.T) {
	page, err := Render(Data{Project: "p", Coord: "SESSION:PANE", Written: "2026-12-01T11:00:00Z", NoteMax: 2000, Questions: Items(sample(), t0.Add(90*time.Minute))})
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "page-golden.html")
	if *update {
		if err := os.WriteFile(golden, page, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(page, want) {
		t.Errorf("page differs from %s (run go test ./internal/qpage -update after checking the change)", golden)
	}
}

// dataOf returns the JSON of the page's data element.
func dataOf(t *testing.T, page string) string {
	t.Helper()
	const open = `<script type="application/json" id="qm-data">`
	i := strings.Index(page, open)
	if i < 0 {
		t.Fatal("no data element")
	}
	rest := page[i+len(open):]
	j := strings.Index(rest, "</script>")
	return rest[:j]
}

func TestRenderEscapes(t *testing.T) {
	hostile := []string{
		`</script><script>alert(1)</script>`,
		`</SCRIPT >`,
		`"quotes' and \backslash`,
		`<b>bold</b> <img src=x onerror=alert(1)>`,
		"a bell \x07, a NUL \x00, an escape \x1b[31m",
		"line separator paragraph",
		`<!-- comment --> & &amp;`,
	}
	for _, s := range hostile {
		q := sample()[0]
		q.Title, q.Context, q.PickReason, q.Blocks, q.Issue = s, s, s, s, s
		q.Options = []questions.Option{{Text: s}}
		q.Pick = 1
		page, err := Render(Data{Coord: s, Questions: Items([]questions.Question{q}, time.Time{})})
		if err != nil {
			t.Fatal(err)
		}
		p := string(page)
		if n := strings.Count(strings.ToLower(p), "</script"); n != 2 {
			t.Errorf("%q: %d closing script tags, want the page's own 2", s, n)
		}
		data := dataOf(t, p)
		for _, bad := range []string{"<", ">", "&", " ", " ", "\x00", "\x07", "\x1b"} {
			if strings.Contains(data, bad) {
				t.Errorf("%q: the data holds a raw %q", s, bad)
			}
		}
		var d Data
		if err := json.Unmarshal([]byte(data), &d); err != nil {
			t.Fatalf("%q: data does not parse: %v", s, err)
		}
		if got := d.Questions[0]; got.Title != s || got.Ctx != s || got.Opts[0] != s || d.Coord != s {
			t.Errorf("%q: round trip gave %+v", s, got)
		}
	}
}

func TestPageDeclaresNoThemeVariable(t *testing.T) {
	page, err := Render(Data{})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(page), ";") {
		if s := strings.TrimSpace(l); strings.HasPrefix(s, "--agterm-") || strings.Contains(s, "{ --agterm-") {
			t.Errorf("the page declares a theme variable: %q", s)
		}
	}
	if !strings.Contains(string(page), `"questions":[]`) {
		t.Error("an empty page has no empty question list")
	}
}

func TestParseMessage(t *testing.T) {
	for _, c := range []struct {
		body string
		ok   bool
		want Message
	}{
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":2,"note":""}`, true, Message{"qm-answer", "p", "0a1", 2, ""}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":0,"note":"free text"}`, true, Message{"qm-answer", "p", "0a1", 0, "free text"}},
		{` {"kind":"qm-answer","project":"p","question":"0a1","choice":1} `, true, Message{"qm-answer", "p", "0a1", 1, ""}},
		{`{"question":"0a1","choice":1}`, false, Message{}},
		{`{"project":"p","question":"0a1","choice":1}`, false, Message{}},
		{`{"kind":"other","project":"p","question":"0a1","choice":1}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1"}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","choice":1}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"../x","choice":1}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0A1","choice":1}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":1,"via":"terminal"}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":"1"}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":1.5}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":1}{"question":"0a2","choice":1}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":1} x`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":1}}`, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":1}]`, false, Message{}},
		{`[]`, false, Message{}},
		{`hello`, false, Message{}},
		{``, false, Message{}},
		{`{"kind":"qm-answer","project":"p","question":"0a1","choice":1,"note":"` + strings.Repeat("x", MaxMessage) + `"}`, false, Message{}},
		// The second kind: a question set aside to discuss (#172).
		{`{"kind":"qm-discuss","project":"p","question":"0a1","note":"talk first"}`, true, Message{"qm-discuss", "p", "0a1", 0, "talk first"}},
		{`{"kind":"qm-discuss","project":"p","question":"0a1"}`, true, Message{"qm-discuss", "p", "0a1", 0, ""}},
		{`{"kind":"qm-discuss","project":"p","question":"0a1","choice":1}`, false, Message{}},
		{`{"kind":"qm-discuss","project":"p","question":"0a1","choice":0}`, false, Message{}},
		{`{"kind":"qm-discuss","project":"p","question":"0a1","choice":null}`, false, Message{}},
		{`{"kind":"qm-discuss","question":"0a1"}`, false, Message{}},
		{`{"kind":"qm-discuss","project":"p"}`, false, Message{}},
		{`{"kind":"qm-discuss","project":"p","question":"../x"}`, false, Message{}},
		{`{"kind":"qm-discuss","project":"p","question":"0a1","via":"page"}`, false, Message{}},
		{`{"kind":"qm-discuss","project":"p","question":"0a1"} x`, false, Message{}},
	} {
		got, err := ParseMessage(c.body)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("ParseMessage(%.60q) = %+v, %v; want ok %v %+v", c.body, got, err, c.ok, c.want)
		}
	}
}

func TestIsAnswer(t *testing.T) {
	for body, want := range map[string]bool{
		`{"kind":"qm-answer","project":"p","question":"0a1","choice":1}`:                               true,
		`{"kind":"qm-answer","question":"x"}`:                                                          true,
		`{"kind":"qm-answer","note":"` + strings.Repeat("x", MaxMessage) + `"}`:                        true,
		`{"kind":"qm-discuss","project":"p","question":"0a1"}`:                                         true,
		`{"kind":"qm-discuss","project":"p","question":"0a1"} trailing junk`:                           true,
		`{"kind":"chat","body":{"kind":"qm-discuss"},"pad":"` + strings.Repeat("x", MaxMessage) + `"}`: false,
		`{"body":"{\"kind\":\"qm-answer\"}","pad":"` + strings.Repeat("x", MaxMessage) + `"}`:          false,
		`{"question":"0a1","choice":1}`:                                                                false,
		`{"kind":"chat","body":"hi"}`:                                                                  false,
		`hello from another agent`:                                                                     false,
		`[]`:                                                                                           false,
	} {
		if got := IsAnswer(body); got != want {
			t.Errorf("IsAnswer(%.50q) = %v", body, got)
		}
	}
}
