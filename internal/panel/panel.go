// Package panel writes the page qm docks at the bottom of agterm's sidebar:
// how many questions wait for the owner, then every running project with its
// unfinished workers, each with its state, model, effort and the share of its
// compact window in use.
//
// The page has no script: a click selects a session through agterm's
// data-agterm attributes. Every text reaches it through html/template, which
// escapes it for the place it stands in, so a project's or a worker's name is
// shown and never run.
package panel

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"slices"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

//go:embed assets/panel.css
var css string

//go:embed assets/panel.html
var page string

// States are the worker states qm watch tells apart, in the order a
// project's line counts them. watch.Unknown is not among them: it is every
// worker's state when the process list was not read, and no page is written
// then.
var States = []watch.State{watch.Working, watch.Waiting, watch.LongWait, watch.Silent, watch.Stopped, watch.Gone}

// marks is the style's class of each state's mark.
var marks = map[watch.State]string{
	watch.Working: "work", watch.Waiting: "wait", watch.LongWait: "long",
	watch.Silent: "quiet", watch.Stopped: "stop", watch.Gone: "gone",
}

// Models and Efforts are those with a colour of their own in the style;
// another one is shown in ink.
var (
	Models  = []string{"opus", "sonnet", "haiku", "fable"}
	Efforts = []string{"low", "medium", "high", "xhigh", "max"}
)

// Unknown is the Share of a worker whose context or compact window is not
// known: the page leaves it out.
const Unknown = -1

// nearFull is the share of the compact window from which it is bold.
const nearFull = 70

// Worker is one unfinished worker. Tab is its agterm session, "" when it has
// none: its row is then no button. Share is in percent.
type Worker struct {
	Name   string
	Tab    string
	State  watch.State
	Model  string
	Effort string
	Share  int
}

// Says is the worker's row in words.
func (w Worker) Says() string {
	s := w.Name + ": " + string(w.State)
	if tier := strings.TrimSpace(w.Model + " " + w.Effort); tier != "" {
		s += ", " + tier
	}
	if w.Share >= 0 {
		s += fmt.Sprintf(", context %d%%", w.Share)
	}
	return s
}

// Project is one running project; Tab is its coordinator's agterm session,
// Prefixes those its workers' names may carry (up.Prefixes), which the rows
// leave out.
type Project struct {
	Name     string
	Tab      string
	Prefixes []string
	Workers  []Worker
}

// Counts is how many of the project's workers are in each state, in words.
func (p Project) Counts() string {
	n := map[watch.State]int{}
	for _, w := range p.Workers {
		n[w.State]++
	}
	var out []string
	for _, s := range States {
		if n[s] > 0 {
			out = append(out, fmt.Sprintf("%d %s", n[s], s))
		}
	}
	if len(out) == 0 {
		return "no workers"
	}
	return strings.Join(out, ", ")
}

// Data is what the page shows. Open counts the questions that wait for the
// owner, Blocking those of them that block work; Discussing, those set aside
// to discuss, are only in the line's tooltip. Unreadable is how many entries
// are missing because their files could not be read. QuestionsRow is the
// agterm session a click on the line selects, "" for none.
type Data struct {
	Written      time.Time
	Open         int
	Blocking     int
	Discussing   int
	Unreadable   int
	QuestionsRow string
	Projects     []Project
}

// view is the template's data: D and what is worked out from it.
type view struct {
	CSS template.CSS
	D   Data
}

// Time is when the page was written, with its day: a page nobody refreshes
// keeps saying so.
func (v view) Time() string { return v.D.Written.Format("Mon 15:04") }

// WrittenAt is that time in full.
func (v view) WrittenAt() string { return v.D.Written.Format("2 January 2006, 15:04") }

// timeLine begins the one line of the page that holds its time. No text on
// the page can hold it: a "<" in a text is escaped.
const timeLine = `<span class="time `

// Undated is page without the line that holds its time, to tell whether two
// pages say the same.
func Undated(page []byte) []byte {
	start := bytes.Index(page, []byte("\n"+timeLine))
	if start < 0 {
		return page
	}
	rest := page[start+1:]
	end := bytes.IndexByte(rest, '\n')
	if end < 0 {
		return page[:start]
	}
	return append(slices.Clone(page[:start]), rest[end:]...)
}

// Hint is the first line's tooltip.
func (v view) Hint() string {
	var s []string
	if v.D.QuestionsRow != "" {
		s = append(s, "Open the Questions page")
	}
	if v.D.Discussing > 0 {
		s = append(s, fmt.Sprintf("%d in discussion", v.D.Discussing))
	}
	return strings.Join(s, "; ")
}

// workerRow is a worker's row as the template reads it.
type workerRow struct {
	W                       Worker
	Head, Tail              string
	Mark                    string
	ModelClass, EffortClass string
	Effort                  string
	Near                    bool
	Share                   string
}

// row works out worker w's row in project p.
func row(p Project, w Worker) workerRow {
	r := workerRow{W: w, Mark: marks[w.State], Effort: w.Effort, Near: w.Share >= nearFull}
	r.Head, r.Tail = ShortName(p.Prefixes, w.Name)
	if slices.Contains(Models, w.Model) {
		r.ModelClass = " " + w.Model
	}
	if slices.Contains(Efforts, w.Effort) {
		r.EffortClass = " " + w.Effort
	}
	if w.Effort == "medium" {
		r.Effort = "med"
	}
	if w.Share >= 0 {
		r.Share = fmt.Sprintf("%d%%", w.Share)
	}
	return r
}

// A name over longName runes keeps its last tailRunes: the end tells apart
// the workers whose names begin alike, and the style cuts what is before it.
const (
	longName  = 13
	tailRunes = 6
)

// ShortName is a worker's name without the first of prefixes it carries, in
// two parts: head, which may be cut, and tail, which is kept ("" for a short
// name).
func ShortName(prefixes []string, name string) (head, tail string) {
	for _, p := range prefixes {
		if short, ok := strings.CutPrefix(name, p+"-"); ok && p != "" && short != "" {
			name = short
			break
		}
	}
	r := []rune(name)
	if len(r) <= longName {
		return name, ""
	}
	return string(r[:len(r)-tailRunes]), string(r[len(r)-tailRunes:])
}

var tmpl = template.Must(template.New("panel").Funcs(template.FuncMap{"row": row}).Parse(page))

// clean is d with every name on one line, without control or direction
// characters. An id is left as it is: a changed one may name another session.
func clean(d Data) Data {
	d.Projects = slices.Clone(d.Projects)
	for i := range d.Projects {
		p := &d.Projects[i]
		p.Name = plain.Line(p.Name)
		p.Workers = slices.Clone(p.Workers)
		for j := range p.Workers {
			w := &p.Workers[j]
			w.Name = plain.Line(w.Name)
			w.Model, w.Effort = plain.Line(w.Model), plain.Line(w.Effort)
		}
	}
	return d
}

// Render writes the page for d.
func Render(d Data) ([]byte, error) {
	var b bytes.Buffer
	if err := tmpl.Execute(&b, view{CSS: template.CSS(css), D: clean(d)}); err != nil { //nolint:gosec // the style is this package's own file
		return nil, fmt.Errorf("panel page: %w", err)
	}
	return b.Bytes(), nil
}
