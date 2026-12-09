// Package questions keeps the questions to the owner (issue #139) of the
// coordinator and of attended workers (#186): one JSON file per question, <state>/questions/<project>/<id>.json,
// written atomically under the folder's lock file. qm ask files them, qm
// questions lists them, qm answer answers them; the watch and the agterm
// page read the same files, so the format and its field names are a
// contract.
package questions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
)

// Version is the version written in every question file.
const Version = 1

// States of a question.
const (
	StateOpen      = "open"
	StateAnswered  = "answered"
	StateWithdrawn = "withdrawn"
)

// ErrNotFound: the project has no question with that id.
var ErrNotFound = errors.New("no such question")

// ErrInvalid marks an answer the store refuses for what it is (a bad id, a
// choice or a note that does not fit the question), not for a failure to
// read or write: errors.Is(err, ErrInvalid). ErrNotFound and a StateError
// are definite refusals too (Definite).
var ErrInvalid = errors.New("invalid answer")

// invalid is an error marked ErrInvalid; its text is err's.
type invalid struct{ error }

func (e invalid) Unwrap() error        { return e.error }
func (e invalid) Is(target error) bool { return target == ErrInvalid }

// Definite says whether err refuses an answer for good: the question does
// not exist, is not open, or the answer does not fit it. Any other error
// (a lock not taken in time, a file not written) may pass on a retry.
func Definite(err error) bool {
	var se *StateError
	return errors.Is(err, ErrInvalid) || errors.Is(err, ErrNotFound) || errors.As(err, &se)
}

// StateError refuses a change to a question that is not open.
type StateError struct {
	ID, State string
}

func (e *StateError) Error() string {
	return fmt.Sprintf("question %s is %s, not open", e.ID, e.State)
}

// Option is one of a question's choices.
type Option struct {
	Text string `json:"text"`
}

// Answer is the owner's answer. Choice is 1-based, 0 when the owner gave a
// note alone; Via says where it was given (terminal, page).
type Answer struct {
	Choice int    `json:"choice"`
	Note   string `json:"note,omitempty"`
	Via    string `json:"via"`
}

// ViaConversation is the via of an answer the coordinator recorded (qm
// questions settle): the ruling the owner gave in the conversation about a
// question in discussion.
const ViaConversation = "conversation"

// Discussion records that the owner set an open question aside to discuss
// it in the conversation (issue #172): since when, the owner's note, and
// where it was set aside (page, terminal). The question stays open.
type Discussion struct {
	Since time.Time `json:"since"`
	Note  string    `json:"note,omitempty"`
	Via   string    `json:"via"`
}

// Draft is what the coordinator sets when it files a question (qm ask FILE).
type Draft struct {
	Title      string   `json:"title"`
	Context    string   `json:"context"`
	Options    []Option `json:"options"`
	Pick       int      `json:"pick"`
	PickReason string   `json:"pick_reason"`
	Blocks     string   `json:"blocks"`
	Blocking   bool     `json:"blocking"`
	Visual     bool     `json:"visual"`
	Link       string   `json:"link"`
	Issue      string   `json:"issue"`
}

// Question is a stored question, version 1.
type Question struct {
	V          int       `json:"v"`
	ID         string    `json:"id"`
	Project    string    `json:"project"`
	Created    time.Time `json:"created"`
	Title      string    `json:"title"`
	Context    string    `json:"context"`
	Options    []Option  `json:"options"`
	Pick       int       `json:"pick"`
	PickReason string    `json:"pick_reason"`
	Blocks     string    `json:"blocks"`
	Blocking   bool      `json:"blocking"`
	Visual     bool      `json:"visual"`
	Link       string    `json:"link"`
	Issue      string    `json:"issue"`
	State      string    `json:"state"`

	AnsweredAt      time.Time `json:"answered_at,omitzero"`
	Answer          *Answer   `json:"answer,omitempty"`
	WithdrawnAt     time.Time `json:"withdrawn_at,omitzero"`
	WithdrawnReason string    `json:"withdrawn_reason,omitempty"`

	// Discussion is set while (and after) the owner set the question aside
	// to discuss; absent from files written before 0.7.0.
	Discussion *Discussion `json:"discussion,omitempty"`

	// Asker is the session name of the attended worker that filed the
	// question (issue #186); empty for the coordinator's, as in every file
	// written before 0.7.0.
	Asker string `json:"asker,omitempty"`
}

// ByCoordinator says whether the coordinator filed q (no worker's name).
func (q Question) ByCoordinator() bool { return q.Asker == "" }

// askerPattern is a worker's session name as qm writes it in file names:
// letters, digits, - and _ only.
var askerPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidAsker says whether name can be a question's asker.
func ValidAsker(name string) bool { return askerPattern.MatchString(name) }

// InDiscussion says whether q is open and set aside to discuss: it waits
// for the conversation, not for the owner on the list.
func (q Question) InDiscussion() bool { return q.State == StateOpen && q.Discussion != nil }

// Waiting says whether q is open and waits for the owner: open and not in
// discussion. Every count of "open" questions uses it.
func (q Question) Waiting() bool { return q.State == StateOpen && q.Discussion == nil }

// idPattern is a question id: lowercase letters, digits and dashes, starting
// with a letter or digit, at most 32 bytes. It is checked before an id
// reaches a path.
var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidID says whether id is a question id.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// projectPattern is a qm up project id (up.ProjectID): ASCII letters,
// digits, "-" and "_".
var projectPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func checkProject(project string) error {
	if !projectPattern.MatchString(project) {
		return fmt.Errorf("bad project id %q", project)
	}
	return nil
}

// MaxFile caps a question file, the one qm ask reads and a stored one.
const MaxFile = 1 << 20

// readCapped reads r whole: an error when it is over MaxFile bytes or not
// UTF-8 (the JSON decoder would silently replace a bad byte).
func readCapped(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFile {
		return nil, fmt.Errorf("over %d bytes", MaxFile)
	}
	if !utf8.Valid(b) {
		return nil, errors.New("not UTF-8")
	}
	return b, nil
}

// decodeOne decodes b, one JSON value and nothing after it, into v; with
// strict, an unknown field is refused.
func decodeOne(b []byte, v any, strict bool) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}

// ParseDraft reads one JSON object of Draft's fields; an unknown field (an
// id, a state), a second value, a file over MaxFile or one that is not UTF-8
// is refused.
func ParseDraft(r io.Reader) (Draft, error) {
	b, err := readCapped(r)
	if err != nil {
		return Draft{}, fmt.Errorf("question file: %w", err)
	}
	var d Draft
	if err := decodeOne(b, &d, true); err != nil {
		return Draft{}, fmt.Errorf("question file: %w", err)
	}
	return d, nil
}

// HasLink says whether d links material (mockups): a link of more than
// white space.
func (d Draft) HasLink() bool { return strings.TrimSpace(d.Link) != "" }

// checkText refuses s over max bytes or not UTF-8, naming field.
func checkText(field, s string, max int) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s: not UTF-8", field)
	}
	if len(s) > max {
		return fmt.Errorf("%s: %d bytes, over %d", field, len(s), max)
	}
	return nil
}

// Validate checks d's fields and bounds (policy.Question*); the error starts
// with the field's name.
func (d Draft) Validate() error {
	if strings.TrimSpace(d.Title) == "" {
		return errors.New("title: required")
	}
	if strings.ContainsAny(d.Title, "\r\n") {
		return errors.New("title: must be one line")
	}
	for _, f := range []struct {
		name, text string
		max        int
	}{
		{"title", d.Title, policy.QuestionTitleMax},
		{"context", d.Context, policy.QuestionContextMax},
		{"pick_reason", d.PickReason, policy.QuestionReasonMax},
		{"blocks", d.Blocks, policy.QuestionBlocksMax},
		{"link", d.Link, policy.QuestionLinkMax},
		{"issue", d.Issue, policy.QuestionIssueMax},
	} {
		if err := checkText(f.name, f.text, f.max); err != nil {
			return err
		}
	}
	if !plain.Exact(d.Link) {
		return errors.New("link: holds a control character or a line break")
	}
	if len(d.Options) > policy.QuestionMaxOptions {
		return fmt.Errorf("options: %d, over %d", len(d.Options), policy.QuestionMaxOptions)
	}
	for i, o := range d.Options {
		field := fmt.Sprintf("options[%d]", i+1)
		if strings.TrimSpace(o.Text) == "" {
			return fmt.Errorf("%s: empty", field)
		}
		if err := checkText(field, o.Text, policy.QuestionOptionMax); err != nil {
			return err
		}
	}
	if d.Pick < 0 || d.Pick > len(d.Options) {
		return fmt.Errorf("pick: %d is not 0 or an option's number (1 to %d)", d.Pick, len(d.Options))
	}
	return nil
}

// Dir is the folder of project's questions.
func Dir(project string) (string, error) {
	if err := checkProject(project); err != nil {
		return "", err
	}
	state, err := paths.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "questions", project), nil
}

// ensureDir creates dir and its parent with mode 0700, and sets that mode
// when they exist.
func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, d := range []string{filepath.Dir(dir), dir} {
		// A folder that is a link is refused, not written through.
		fi, err := os.Lstat(d)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a folder (a link?)", d)
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// lock takes the folder's lock file (.lock), waiting for another writer
// until ctx ends: every change to the folder is made under it. unlock
// releases it.
func lock(ctx context.Context, dir string) (unlock func(), err error) {
	if err := ensureDir(dir); err != nil {
		return nil, err
	}
	return LockFile(ctx, filepath.Join(dir, ".lock"))
}

// LockFile takes an exclusive lock on the file at path (made 0600 when
// missing; a link is refused), waiting until ctx ends. unlock releases it.
func LockFile(ctx context.Context, path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, fmt.Errorf("lock: %w", err)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("lock: another qm holds %s: %w", filepath.Base(path), ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// EnsureDir is Dir, made (mode 0700) when missing; a folder that is a link
// is refused.
func EnsureDir(project string) (string, error) {
	dir, err := Dir(project)
	if err != nil {
		return "", err
	}
	return dir, ensureDir(dir)
}

// idWidth is the width of an id's time part: the filing second in base 36,
// padded with zeros so ids sort as their times do (seven digits last past
// the year 4000).
const idWidth = 7

// suffixes tell apart questions filed in the same second, in sort order.
const suffixes = "23456789abcdefghijklmnopqrstuvwxyz"

// newID is a free id in dir for a question filed at now: its second, and
// a dash and a suffix when that is taken. It runs under the lock.
func newID(dir string, now time.Time) (string, error) {
	base := strconv.FormatInt(now.Unix(), 36)
	if len(base) < idWidth {
		base = strings.Repeat("0", idWidth-len(base)) + base
	}
	candidates := []string{base}
	for _, s := range suffixes {
		candidates = append(candidates, base+"-"+string(s))
	}
	for _, id := range candidates {
		if _, err := os.Lstat(filepath.Join(dir, id+".json")); errors.Is(err, fs.ErrNotExist) {
			return id, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("more than %d questions filed in one second", len(candidates))
}

// File validates d and stores it as a new open question of project, filed
// at now (UTC), by the coordinator.
func File(project string, d Draft, now time.Time) (Question, error) {
	return FileBy(project, "", d, now)
}

// FileBy is File for asker: an attended worker's session name, or "" for
// the coordinator.
func FileBy(project, asker string, d Draft, now time.Time) (Question, error) {
	if asker != "" && !ValidAsker(asker) {
		return Question{}, fmt.Errorf("asker: bad session name %q", asker)
	}
	if err := d.Validate(); err != nil {
		return Question{}, err
	}
	dir, err := Dir(project)
	if err != nil {
		return Question{}, fmt.Errorf("file question: %w", err)
	}
	unlock, err := lock(context.Background(), dir)
	if err != nil {
		return Question{}, fmt.Errorf("file question: %w", err)
	}
	defer unlock()
	id, err := newID(dir, now)
	if err != nil {
		return Question{}, fmt.Errorf("file question: %w", err)
	}
	q := Question{
		V: Version, ID: id, Project: project, Created: now.UTC(),
		Title: d.Title, Context: d.Context, Options: d.Options, Pick: d.Pick, PickReason: d.PickReason,
		Blocks: d.Blocks, Blocking: d.Blocking, Visual: d.Visual, Link: d.Link, Issue: d.Issue,
		State: StateOpen, Asker: asker,
	}
	if q.Options == nil {
		q.Options = []Option{}
	}
	if err := write(dir, q); err != nil {
		return Question{}, fmt.Errorf("file question: %w", err)
	}
	return q, nil
}

// write stores q as <dir>/<id>.json: a 0600 temporary file, synced, then
// renamed over it, so a reader sees the old file or the new one.
func write(dir string, q Question) (err error) {
	b, err := json.MarshalIndent(q, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".q-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(append(b, '\n')); err != nil {
		return err
	}
	if err = tmp.Chmod(0o600); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(dir, q.ID+".json")); err != nil {
		return err
	}
	// The rename is durable once the folder is synced.
	d, err := os.Open(dir)
	if err != nil {
		return nil
	}
	_ = d.Sync()
	_ = d.Close()
	return nil
}

// read reads the question file at path, which must be a regular file (a
// link or a named pipe is refused, without waiting on it), be project's,
// hold the id of its file name and be a valid question (check).
func read(path, project string) (Question, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Question{}, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return Question{}, err
	}
	if !fi.Mode().IsRegular() {
		return Question{}, errors.New("not a regular file")
	}
	b, err := readCapped(f)
	if err != nil {
		return Question{}, err
	}
	var q Question
	if err := decodeOne(b, &q, false); err != nil {
		return Question{}, err
	}
	if id := strings.TrimSuffix(filepath.Base(path), ".json"); q.ID != id || !ValidID(q.ID) {
		return Question{}, fmt.Errorf("it holds id %q, not its file name's %q", q.ID, id)
	}
	if q.Project != project {
		return Question{}, fmt.Errorf("it holds project %q, not %q", q.Project, project)
	}
	if err := q.check(); err != nil {
		return Question{}, err
	}
	return q, nil
}

// check says what is wrong with a stored question: its version, its fields
// as Draft.Validate checks them, its filing time, and the fields of its
// state.
func (q Question) check() error {
	switch {
	case q.V > Version:
		return fmt.Errorf("version %d, newer than this qm reads (%d): upgrade qm", q.V, Version)
	case q.V < 1:
		return errors.New("v: missing")
	case q.Created.IsZero():
		return errors.New("created: missing")
	}
	d := Draft{Title: q.Title, Context: q.Context, Options: q.Options, Pick: q.Pick, PickReason: q.PickReason,
		Blocks: q.Blocks, Blocking: q.Blocking, Visual: q.Visual, Link: q.Link, Issue: q.Issue}
	if err := d.Validate(); err != nil {
		return err
	}
	if q.Asker != "" && !ValidAsker(q.Asker) {
		return errors.New("asker: not a session name")
	}
	if d := q.Discussion; d != nil {
		if d.Since.IsZero() || len(d.Note) > policy.QuestionNoteMax || !viaPattern.MatchString(d.Via) {
			return errors.New("discussion: no time, a note over its bound or a bad via")
		}
	}
	answered := q.Answer != nil || !q.AnsweredAt.IsZero()
	withdrawn := q.WithdrawnReason != "" || !q.WithdrawnAt.IsZero()
	switch q.State {
	case StateOpen:
		if answered || withdrawn {
			return errors.New("state: open, with an answer or a withdrawal")
		}
	case StateAnswered:
		switch a := q.Answer; {
		case a == nil || q.AnsweredAt.IsZero():
			return errors.New("answer: an answered question without its answer or time")
		case a.Choice < 0 || a.Choice > len(q.Options) || (a.Choice == 0 && strings.TrimSpace(a.Note) == ""):
			return fmt.Errorf("answer: choice %d of %d options, or neither a choice nor a note", a.Choice, len(q.Options))
		case len(a.Note) > policy.QuestionNoteMax || !viaPattern.MatchString(a.Via):
			return errors.New("answer: note over its bound or a bad via")
		case withdrawn:
			return errors.New("state: answered, with a withdrawal")
		}
	case StateWithdrawn:
		if q.WithdrawnAt.IsZero() || answered || len(q.WithdrawnReason) > policy.QuestionReasonMax {
			return errors.New("withdrawn_at: missing, or an answer, or a reason over its bound")
		}
	default:
		return fmt.Errorf("state: unknown %q", q.State)
	}
	return nil
}

// Load reads question id of project: ErrNotFound when there is none.
func Load(project, id string) (Question, error) {
	if !ValidID(id) {
		return Question{}, fmt.Errorf("bad question id %q", id)
	}
	dir, err := Dir(project)
	if err != nil {
		return Question{}, err
	}
	path := filepath.Join(dir, id+".json")
	q, err := read(path, project)
	if errors.Is(err, fs.ErrNotExist) {
		return Question{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return Question{}, fmt.Errorf("question file %s: %w", path, err)
	}
	return q, nil
}

// List reads every question of project, in id order (the filing order). A
// file that is not a valid question is left out and named in bad, so one
// bad file does not hide the rest. A missing folder holds none.
func List(project string) (qs []Question, bad []error) {
	dir, err := Dir(project)
	if err != nil {
		return nil, []error{err}
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []error{fmt.Errorf("questions: %w", err)}
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue // the lock, a temporary file of write, another file
		}
		path := filepath.Join(dir, name)
		q, err := read(path, project)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since the listing
		}
		if err != nil {
			bad = append(bad, fmt.Errorf("question file %s: %w", path, err))
			continue
		}
		qs = append(qs, q)
	}
	return qs, bad
}

// Sort orders questions as qm questions lists them: the questions in
// discussion after the others, then blocking first, then oldest first, then
// by id.
func Sort(qs []Question) {
	slices.SortStableFunc(qs, func(a, b Question) int {
		if a.InDiscussion() != b.InDiscussion() {
			if b.InDiscussion() {
				return -1
			}
			return 1
		}
		if a.Blocking != b.Blocking {
			if a.Blocking {
				return -1
			}
			return 1
		}
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}

// change reads question id under the folder's lock, refuses it when it is
// not open, applies edit and stores the result.
func change(ctx context.Context, project, id string, edit func(*Question) error) (Question, error) {
	if !ValidID(id) {
		return Question{}, invalid{fmt.Errorf("bad question id %q", id)}
	}
	dir, err := Dir(project)
	if err != nil {
		return Question{}, err
	}
	unlock, err := lock(ctx, dir)
	if err != nil {
		return Question{}, err
	}
	defer unlock()
	q, err := Load(project, id)
	if err != nil {
		return Question{}, err
	}
	if q.State != StateOpen {
		return Question{}, &StateError{ID: id, State: q.State}
	}
	if err := edit(&q); err != nil {
		return Question{}, err
	}
	if err := write(dir, q); err != nil {
		return Question{}, err
	}
	return q, nil
}

// viaPattern names where an answer was given.
var viaPattern = regexp.MustCompile(`^[a-z]{1,20}$`)

// AnswerQuestion answers open question id: choice is an option's number
// (when the question has options) or 0, note free text; one of the two at
// least. A question that is not open is refused with a StateError.
func AnswerQuestion(project, id string, choice int, note, via string, now time.Time) (Question, error) {
	return AnswerQuestionCtx(context.Background(), project, id, choice, note, via, now)
}

// AnswerQuestionCtx is AnswerQuestion, which waits for the folder's lock
// only until ctx ends. A refusal for what the answer is matches ErrInvalid.
func AnswerQuestionCtx(ctx context.Context, project, id string, choice int, note, via string, now time.Time) (Question, error) {
	if !viaPattern.MatchString(via) {
		return Question{}, invalid{fmt.Errorf("via: bad value %q", via)}
	}
	if err := checkText("note", note, policy.QuestionNoteMax); err != nil {
		return Question{}, invalid{err}
	}
	return change(ctx, project, id, func(q *Question) error {
		return setAnswer(q, choice, note, via, now)
	})
}

// setAnswer answers q, which is open, after checking choice and note
// against it.
func setAnswer(q *Question, choice int, note, via string, now time.Time) error {
	switch {
	case len(q.Options) == 0 && choice != 0:
		return invalid{fmt.Errorf("choice: question %s has no options; answer with a note", q.ID)}
	case choice < 0 || choice > len(q.Options):
		return invalid{fmt.Errorf("choice: %d is not an option's number (1 to %d)", choice, len(q.Options))}
	case choice == 0 && strings.TrimSpace(note) == "":
		if len(q.Options) == 0 {
			return invalid{errors.New("note: required, the question has no options")}
		}
		return invalid{errors.New("choice: give a choice or a note")}
	}
	q.State, q.AnsweredAt = StateAnswered, now.UTC()
	q.Answer = &Answer{Choice: choice, Note: note, Via: via}
	return nil
}

// ErrNotInDiscussion refuses Settle on an open question the owner did not
// set aside: the owner answers it, with qm answer or on the page.
var ErrNotInDiscussion = errors.New("not in discussion")

// Discuss sets open question id aside to discuss in the conversation: the
// first time records the moment, note and via; a later time keeps the
// first moment and takes note when one is given. A question that is not
// open is refused with a StateError.
func Discuss(ctx context.Context, project, id, note, via string, now time.Time) (Question, error) {
	q, _, err := discuss(ctx, project, id, note, via, now, true)
	return q, err
}

// DiscussOnce is Discuss that leaves a question already in discussion as it
// is (set false): for a set-aside that may be delivered twice, so a second
// delivery never replaces a newer note.
func DiscussOnce(ctx context.Context, project, id, note, via string, now time.Time) (q Question, set bool, err error) {
	return discuss(ctx, project, id, note, via, now, false)
}

func discuss(ctx context.Context, project, id, note, via string, now time.Time, again bool) (Question, bool, error) {
	if !viaPattern.MatchString(via) {
		return Question{}, false, invalid{fmt.Errorf("via: bad value %q", via)}
	}
	if err := checkText("note", note, policy.QuestionNoteMax); err != nil {
		return Question{}, false, invalid{err}
	}
	set := true
	q, err := change(ctx, project, id, func(q *Question) error {
		switch {
		case q.Discussion == nil:
			q.Discussion = &Discussion{Since: now.UTC(), Note: note, Via: via}
		case !again:
			set = false
		case strings.TrimSpace(note) != "":
			q.Discussion.Note = note
		}
		return nil
	})
	return q, set && err == nil, err
}

// Settle records the ruling the owner gave in the conversation on question
// id, which must be in discussion (else ErrNotInDiscussion): choice as
// AnswerQuestion takes it, and note, required, the ruling in the owner's
// words. The answer's via is ViaConversation.
func Settle(ctx context.Context, project, id string, choice int, note string, now time.Time) (Question, error) {
	if strings.TrimSpace(note) == "" {
		return Question{}, invalid{errors.New("note: required, the ruling the owner gave")}
	}
	if err := checkText("note", note, policy.QuestionNoteMax); err != nil {
		return Question{}, invalid{err}
	}
	return change(ctx, project, id, func(q *Question) error {
		if q.Discussion == nil {
			return fmt.Errorf("question %s: %w; answer it with qm answer", id, ErrNotInDiscussion)
		}
		return setAnswer(q, choice, note, ViaConversation, now)
	})
}

// Withdraw withdraws open question id, a question that no longer matters,
// with the reason why.
func Withdraw(project, id, why string, now time.Time) (Question, error) {
	if strings.TrimSpace(why) == "" {
		return Question{}, errors.New("why: required")
	}
	if err := checkText("why", why, policy.QuestionReasonMax); err != nil {
		return Question{}, err
	}
	return change(context.Background(), project, id, func(q *Question) error {
		q.State, q.WithdrawnAt, q.WithdrawnReason = StateWithdrawn, now.UTC(), why
		return nil
	})
}

// GateText is the question as the ask gate reads it: its title, then each
// option on its own line.
func (d Draft) GateText() string {
	var b bytes.Buffer
	b.WriteString(d.Title)
	for i, o := range d.Options {
		fmt.Fprintf(&b, "\n%d. %s", i+1, o.Text)
	}
	return b.String()
}

// Age is how long ago a question was filed, for a list: whole seconds under
// a minute, minutes under an hour, hours under two days, else days.
func Age(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}
