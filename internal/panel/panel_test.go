package panel

import (
	"flag"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

var update = flag.Bool("update", false, "write the golden page again")

var written = time.Date(2026, 1, 2, 9, 5, 0, 0, time.UTC)

func render(t *testing.T, d Data) string {
	t.Helper()
	if d.Written.IsZero() {
		d.Written = written
	}
	b, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// body is the page without its style, so a class named in the style is not
// taken for one in use.
func body(t *testing.T, d Data) string {
	t.Helper()
	_, b, ok := strings.Cut(render(t, d), "<body>")
	if !ok {
		t.Fatal("no body")
	}
	return b
}

func one(w Worker) Data {
	return Data{Projects: []Project{{Name: "demo", Tab: "TAB-C", Workers: []Worker{w}}}}
}

func TestEachStateHasItsOwnMarkAndWord(t *testing.T) {
	seen := map[string]watch.State{}
	for _, s := range States {
		b := body(t, one(Worker{Name: "demo-api", Tab: "TAB-1", State: s, Model: "opus", Effort: "high", Share: 12}))
		m := regexp.MustCompile(`<i class="sq ([a-z]+)">`).FindStringSubmatch(b)
		if m == nil {
			t.Fatalf("%s: no mark in %s", s, b)
		}
		if old, ok := seen[m[1]]; ok {
			t.Errorf("%s and %s share the mark %s", s, old, m[1])
		}
		seen[m[1]] = s
		if !strings.Contains(css, ".sq."+m[1]) {
			t.Errorf("%s: the style has no .sq.%s", s, m[1])
		}
		if !strings.Contains(b, "1 "+string(s)) || !strings.Contains(b, "demo-api: "+string(s)) {
			t.Errorf("%s is not said in words: %s", s, b)
		}
	}
}

func TestEachModelAndEffortHasItsOwnColour(t *testing.T) {
	slot := func(class string) string {
		m := regexp.MustCompile(`(?m)^\.` + regexp.QuoteMeta(class) + ` \{ color: color-mix\(in oklab, var\(--agterm-color-(\d+), #[0-9a-f]{6}\) 72%, var\(--fg\)\); \}$`).FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("no colour for .%s", class)
		}
		return m[1]
	}
	want := map[string]string{"m.opus": "5", "m.sonnet": "4", "e.medium": "6", "e.high": "2"}
	used := map[string]string{"1": "blocks work", "3": "a waiting question"}
	var classes []string
	for _, m := range Models {
		classes = append(classes, "m."+m)
	}
	for _, e := range Efforts {
		classes = append(classes, "e."+e)
	}
	for _, c := range classes {
		s := slot(c)
		if old, ok := used[s]; ok {
			t.Errorf("%s has slot %s, which is %s", c, s, old)
		}
		used[s] = c
		if w := want[c]; w != "" && s != w {
			t.Errorf("%s has slot %s, want %s", c, s, w)
		}
	}
	for _, m := range Models {
		for _, e := range Efforts {
			b := body(t, one(Worker{Name: "demo-api", Tab: "T", State: watch.Working, Model: m, Effort: e, Share: 1}))
			if !strings.Contains(b, `<span class="m `+m+`">`+m+`</span>`) || !strings.Contains(b, `<span class="e `+e+`">`) {
				t.Errorf("%s %s: %s", m, e, b)
			}
		}
	}
}

func TestAnUnknownModelIsShownAsTextWithoutAColour(t *testing.T) {
	b := body(t, one(Worker{Name: "demo-api", Tab: "T", State: watch.Working, Model: "other-1", Effort: "odd", Share: Unknown}))
	if !strings.Contains(b, `<span class="m">other-1</span> <span class="e">odd</span>`) {
		t.Error(b)
	}
	if strings.Contains(b, "%") {
		t.Errorf("a share nobody knows is shown: %s", b)
	}
}

func TestTheShareIsBoldFromSeventy(t *testing.T) {
	for share, bold := range map[int]bool{0: false, 69: false, 70: true, 104: true} {
		b := body(t, one(Worker{Name: "demo-api", Tab: "T", State: watch.Working, Model: "opus", Effort: "high", Share: share}))
		if got := strings.Contains(b, `class="pc near"`); got != bold {
			t.Errorf("%d%%: bold %v", share, got)
		}
	}
}

func TestQuestionsLine(t *testing.T) {
	cases := []struct {
		name string
		d    Data
		want []string
		not  []string
	}{
		{"none", Data{}, []string{"No questions", `<div class="ask"`}, []string{"dot", "says block", "session.select"}},
		{"waiting", Data{Open: 1, QuestionsRow: "ROW"}, []string{`1<span class="wide"> question</span><span class="narrow"> open</span>`, `<i class="dot">`, `data-agterm-target="ROW"`}, []string{"says block", "dot block"}},
		{"blocking", Data{Open: 3, Blocking: 1, QuestionsRow: "ROW"}, []string{`3<span class="wide"> questions</span>`, `<i class="dot block">`, `<span class="says block">1 block`}, nil},
		{"no row", Data{Open: 2}, []string{`2<span class="wide"> questions</span>`, `<div class="ask"`}, []string{"session.select"}},
	}
	for _, c := range cases {
		b := body(t, c.d)
		for _, w := range c.want {
			if !strings.Contains(b, w) {
				t.Errorf("%s: no %q in %s", c.name, w, b)
			}
		}
		for _, w := range c.not {
			if strings.Contains(b, w) {
				t.Errorf("%s: %q in %s", c.name, w, b)
			}
		}
	}
}

func TestProjectWithoutWorkersAndNoProject(t *testing.T) {
	if b := body(t, Data{Projects: []Project{{Name: "demo", Tab: "T"}}}); !strings.Contains(b, "no workers") {
		t.Error(b)
	}
	if b := body(t, Data{}); !strings.Contains(b, "No project is running") {
		t.Error(b)
	}
}

func TestCountsAreInOneOrder(t *testing.T) {
	p := Project{Name: "demo", Workers: []Worker{{State: watch.Stopped}, {State: watch.Working}, {State: watch.Gone}, {State: watch.Working}, {State: watch.Waiting}, {State: watch.Silent}, {State: watch.LongWait}}}
	if got, want := p.Counts(), "2 working, 1 waiting, 1 long-wait, 1 silent, 1 stopped, 1 gone"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestTheTimeOfTheLastWritingIsShown(t *testing.T) {
	b := body(t, Data{})
	if !strings.Contains(b, "Fri 09:05") || !strings.Contains(b, "2 January 2026") {
		t.Error(b)
	}
}

func TestUndatedLeavesOutTheTimeAlone(t *testing.T) {
	d := Data{Open: 1, QuestionsRow: "ROW", Projects: []Project{{Name: "\n<span class=\"time x", Tab: "T"}}}
	page := func(at time.Time) string {
		d.Written = at
		return string(Undated([]byte(render(t, d))))
	}
	a := page(written)
	if a != page(written.Add(26*time.Hour)) {
		t.Error("the time is in the undated page")
	}
	if strings.Contains(a, "09:05") || !strings.Contains(a, "</html>") || !strings.Contains(a, "1<span class=\"wide\"> question") {
		t.Error(a)
	}
	d.Open = 2
	if a == page(written) {
		t.Error("a second question is no change")
	}
}

func TestWhatCouldNotBeReadIsCounted(t *testing.T) {
	if b := body(t, Data{Unreadable: 2}); !strings.Contains(b, ">2 unreadable</p>") {
		t.Error(b)
	}
	if b := body(t, Data{}); strings.Contains(b, "unreadable") {
		t.Error(b)
	}
}

// A changed id could be that of another session.
func TestAnIDIsNotNormalised(t *testing.T) {
	if b := body(t, one(Worker{Name: "demo-api", Tab: "TAB\u202e-1", State: watch.Working})); !strings.Contains(b, "data-agterm-target=\"TAB\u202e-1\"") {
		t.Error(b)
	}
}

func TestShortName(t *testing.T) {
	cases := []struct{ project, name, head, tail string }{
		{"demo", "demo-api", "api", ""},
		{"demo", "other-api", "other-api", ""},
		{"demo", "demo-", "demo-", ""},
		{"demo", "demo-overlay-styling-design", "overlay-styling-", "design"},
		{"demo", "demo-thirteen-char", "thirteen-char", ""},
		{"", "a", "a", ""},
		{"demo", "old-api", "api", ""},
		{"demo", "demo-ääääääääääääää", "ääääääää", "ääääää"},
	}
	for _, c := range cases {
		if h, tl := ShortName([]string{"", "old", c.project}, c.name); h != c.head || tl != c.tail {
			t.Errorf("%s: %q %q", c.name, h, tl)
		}
	}
}

func TestEveryTextIsEscaped(t *testing.T) {
	bad := `x"><script>alert(1)</script><b a='`
	b := body(t, Data{Open: 1, Blocking: 1, QuestionsRow: bad, Projects: []Project{{Name: bad, Tab: bad, Workers: []Worker{
		{Name: bad + "-tail-of-the-name", Tab: bad, State: watch.State(bad), Model: bad, Effort: bad, Share: 3},
	}}}})
	for _, w := range []string{"<script", "<b ", `x">`, "a='"} {
		if strings.Contains(b, w) {
			t.Errorf("%q got through: %s", w, b)
		}
	}
}

func TestThePageRunsNothingAndLoadsNothing(t *testing.T) {
	p := render(t, one(Worker{Name: "demo-api", Tab: "T", State: watch.Working, Model: "opus", Effort: "high", Share: 3}))
	for _, w := range []string{"<script", "http:", "https:", "url(", "@import", "onclick", "--agterm-background:", "--agterm-foreground:"} {
		if strings.Contains(p, w) {
			t.Errorf("the page has %q", w)
		}
	}
	// A hex is only ever the fallback of a theme variable.
	rest := regexp.MustCompile(`var\(--agterm-[a-z0-9-]+, #[0-9a-f]{6}\)`).ReplaceAllString(p, "")
	if m := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).FindString(rest); m != "" {
		t.Errorf("a colour of its own: %s", m)
	}
}

func TestGoldenPage(t *testing.T) {
	d := Data{Written: written, Open: 2, Blocking: 1, QuestionsRow: "ROW-Q", Projects: []Project{
		{Name: "alpha", Tab: "TAB-A", Prefixes: []string{"alpha"}, Workers: []Worker{
			{Name: "alpha-api", Tab: "TAB-1", State: watch.Working, Model: "opus", Effort: "high", Share: 42},
			{Name: "alpha-overlay-styling-design", Tab: "TAB-2", State: watch.Waiting, Model: "sonnet", Effort: "medium", Share: 71},
			{Name: "alpha-tests", State: watch.Gone, Model: "haiku", Effort: "low", Share: Unknown},
		}},
		{Name: "beta", Tab: "TAB-B"},
	}}
	got := render(t, d)
	const path = "testdata/panel-golden.html"
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("the page changed; if it should, run go test ./internal/panel -update")
	}
}
