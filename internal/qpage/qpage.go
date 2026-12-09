// Package qpage writes the question list's page for agterm (issue #139):
// one self-contained HTML file per project, the "Palette" design's CSS and
// script embedded, the questions as data. The page shows the project's open
// questions and sends an answer as agterm mail to the coordinator's pane,
// which qm questions collect takes (Message, ParseMessage).
//
// Every text of a question file reaches the page as JSON inside a script
// element of type application/json, which the browser never runs; the JSON
// is written with <, > and & escaped, so no text can close that element, and
// the page's script puts each text in place with textContent.
package qpage

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

//go:embed assets/palette.css
var css string

//go:embed assets/palette.js
var script string

// Item is one question as the page reads it. Rec is the coordinator's pick,
// 0-based, nil for none; Done is the answer of a question answered since
// the page was last written, nil while it is open.
type Item struct {
	ID       string   `json:"id"`
	Ref      string   `json:"ref"`
	Title    string   `json:"title"`
	Ctx      string   `json:"ctx"`
	Opts     []string `json:"opts"`
	Rec      *int     `json:"rec"`
	Why      string   `json:"why"`
	Blocks   string   `json:"blocks"`
	Blocking bool     `json:"blocking"`
	Created  string   `json:"created"`
	Link     *Link    `json:"link"`
	Done     *Done    `json:"done"`
	Aside    *Aside   `json:"aside"`
	// Asker is the attended worker that asked (#186), "" for the
	// coordinator: the page says "asked by" it and names it where it would
	// name the coordinator.
	Asker string `json:"asker"`
}

// Aside is a question set aside to discuss: since when (RFC 3339) and the
// owner's note.
type Aside struct {
	Since string `json:"since"`
	Note  string `json:"note"`
}

// Link is a question's link: Href is set only for an http or https URL,
// which the page shows as a real link; anything else is shown as text.
type Link struct {
	Href  string `json:"href"`
	Label string `json:"label"`
}

// Done is an answer as the page shows it: Choice 0-based, -1 for a note
// alone.
type Done struct {
	Choice int    `json:"choice"`
	Note   string `json:"note"`
}

// Data is the page's data: the project, the mailbox answers go to
// (SESSION:PANE-ID, "" when there is none), when the page was written and
// when qm last read that mailbox through (RFC 3339, "" for never), the
// longest note the store takes, in bytes, and the questions in
// the order shown.
type Data struct {
	Project   string `json:"project"`
	Coord     string `json:"coord"`
	Written   string `json:"written"`
	Collected string `json:"collected"`
	NoteMax   int    `json:"note_max"`
	Questions []Item `json:"questions"`
}

// Items turns questions into the page's items, in the order given: each
// open question, and each answered at or after since (the answer's moment is
// kept for one more write). Withdrawn questions, and older answers, are left
// out.
func Items(qs []questions.Question, since time.Time) []Item {
	out := []Item{}
	for _, q := range qs {
		var done *Done
		switch q.State {
		case questions.StateOpen:
		case questions.StateAnswered:
			if q.Answer == nil || since.IsZero() || q.AnsweredAt.Before(since) {
				continue
			}
			done = &Done{Choice: q.Answer.Choice - 1, Note: q.Answer.Note}
		default:
			continue
		}
		it := Item{
			ID: q.ID, Ref: q.ID, Title: q.Title, Ctx: q.Context, Opts: []string{},
			Why: q.PickReason, Blocks: q.Blocks, Blocking: q.Blocking,
			Created: q.Created.UTC().Format(time.RFC3339), Done: done, Asker: q.Asker,
		}
		if q.Issue != "" {
			it.Ref = q.Issue
		}
		if q.InDiscussion() {
			it.Aside = &Aside{Since: q.Discussion.Since.UTC().Format(time.RFC3339), Note: q.Discussion.Note}
		}
		for _, o := range q.Options {
			it.Opts = append(it.Opts, o.Text)
		}
		if q.Pick > 0 {
			r := q.Pick - 1
			it.Rec = &r
		}
		if l := strings.TrimSpace(q.Link); l != "" {
			it.Link = &Link{Href: webLink(l), Label: l}
		}
		out = append(out, it)
	}
	return out
}

// webLink is s when it is an absolute http or https URL with a host, else
// "": a javascript:, data: or file: link is never made clickable.
func webLink(s string) string {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

// Render writes the page for d.
func Render(d Data) ([]byte, error) {
	if d.Questions == nil {
		d.Questions = []Item{}
	}
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	enc.SetEscapeHTML(true) // <, > and & as \u escapes: nothing can close the script element
	if err := enc.Encode(d); err != nil {
		return nil, fmt.Errorf("page data: %w", err)
	}
	var b bytes.Buffer
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\"><head><meta charset=\"utf-8\">" +
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>Questions</title>\n<style>\n")
	b.WriteString(css)
	b.WriteString("</style></head>\n<body><div id=\"app\"></div>\n<script type=\"application/json\" id=\"qm-data\">")
	b.Write(bytes.TrimRight(data.Bytes(), "\n"))
	b.WriteString("</script>\n<script>\n")
	b.WriteString(script)
	b.WriteString("</script></body></html>\n")
	return b.Bytes(), nil
}

// MessageKind marks the page's answers among the other mail of the
// coordinator's pane, which qm leaves alone.
const MessageKind = "qm-answer"

// DiscussKind marks the page's second kind of message: the owner set a
// question aside to discuss it in the conversation (#172). It carries the
// project, the question and the owner's note, and no choice.
const DiscussKind = "qm-discuss"

// Message is what the page sends: its kind (MessageKind or DiscussKind),
// the project and the question's id, for an answer the option's number
// (1-based, 0 for a note alone), and the owner's note.
type Message struct {
	Kind     string `json:"kind"`
	Project  string `json:"project"`
	Question string `json:"question"`
	Choice   int    `json:"choice"`
	Note     string `json:"note"`
}

// MaxMessage caps a message's body.
const MaxMessage = 16 << 10

// ParseMessage reads body as one Message, strictly: one JSON object with
// only its fields (project and question required; choice required in an
// answer and refused in a discussion), nothing after it, within
// MaxMessage. It checks the shape only; the caller checks the project, the
// store the id, the choice and the note against the question.
func ParseMessage(body string) (Message, error) {
	if len(body) > MaxMessage {
		return Message{}, fmt.Errorf("over %d bytes", MaxMessage)
	}
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	var raw struct {
		Kind     *string `json:"kind"`
		Project  *string `json:"project"`
		Question *string `json:"question"`
		Choice   *int    `json:"choice"`
		Note     *string `json:"note"`
	}
	if err := dec.Decode(&raw); err != nil {
		return Message{}, fmt.Errorf("not an answer: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Message{}, errors.New("not an answer: more after the JSON object")
	}
	if raw.Kind == nil || raw.Project == nil || raw.Question == nil {
		return Message{}, errors.New("not an answer: kind, project and question are required")
	}
	switch *raw.Kind {
	case MessageKind:
		if raw.Choice == nil {
			return Message{}, errors.New("not an answer: choice is required")
		}
	case DiscussKind:
		// Present at all, null included (which decodes to nil), is refused.
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(body), &fields) != nil {
			return Message{}, errors.New("not a discussion")
		}
		if _, ok := fields["choice"]; ok {
			return Message{}, errors.New("not a discussion: it holds a choice")
		}
	default:
		return Message{}, errors.New("not an answer: unknown kind")
	}
	if !questions.ValidID(*raw.Question) {
		return Message{}, errors.New("not an answer: bad question id")
	}
	m := Message{Kind: *raw.Kind, Project: *raw.Project, Question: *raw.Question}
	if raw.Choice != nil {
		m.Choice = *raw.Choice
	}
	if raw.Note != nil {
		m.Note = *raw.Note
	}
	return m, nil
}

// IsAnswer says whether body is meant as a message of the page: a JSON
// object whose kind is MessageKind or DiscussKind, valid or not. Other mail
// is not qm's.
func IsAnswer(body string) bool {
	// The first JSON value's top-level kind decides, whatever follows it or
	// is nested in it: trailing junk after a page's message is still qm's
	// (and dropped as invalid), a kind nested in other mail is not.
	var m map[string]json.RawMessage
	if json.NewDecoder(strings.NewReader(body)).Decode(&m) != nil {
		return false
	}
	var kind string
	return json.Unmarshal(m["kind"], &kind) == nil && (kind == MessageKind || kind == DiscussKind)
}
