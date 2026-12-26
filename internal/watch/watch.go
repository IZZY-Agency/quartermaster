package watch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// ErrUnknownName marks a watched name the project has no worker of.
var ErrUnknownName = errors.New("unknown worker")

// Snapshot is the project's workers at one check. Note, when set, says why
// the states are unknown (the process list failed); such a snapshot's
// membership is not trusted.
type Snapshot struct {
	Rows []Row
	Note string
	// Problems are the task problems the project's sessions and reviewers
	// recorded (Problems), reported or not.
	Problems []Problem
}

// Mark is what watches reported about one worker: the stop (its turn's
// end, Unix nanoseconds), the silence and the long wait (the activity each
// was measured from) and the disappearance (the session id that went).
type Mark struct {
	Stop   int64 `json:"stop,omitempty"`
	Silent int64 `json:"silent,omitempty"`
	// Waited is the long wait that was reported: the activity the wait was
	// measured from.
	Waited int64  `json:"waited,omitempty"`
	Gone   string `json:"gone,omitempty"`
	// GoneAt is when the disappearance was claimed (Unix nanoseconds); a
	// mark without one is older than any snapshot.
	GoneAt int64 `json:"gone_at,omitempty"`
	// Tint is the tint a watch last gave the worker's tab, in the store of the
	// tints (Deps.Tints) only.
	Tint TintMark `json:"tint,omitzero"`
	// Answered is a question's answer that was reported (its answered_at, Unix
	// nanoseconds), under the key questionKey(id).
	Answered int64 `json:"answered,omitempty"`
	// Under the key discussionKey(id), Answered is instead the moment a
	// question was set aside to discuss (Unix nanoseconds) that was reported:
	// a field a 0.6.3 watch keeps when it rewrites the file.
}

// Marks holds the marks by worker session id (Row.SessionID).
type Marks map[string]Mark

func (m Marks) clone() Marks {
	if m == nil {
		return Marks{}
	}
	return maps.Clone(m)
}

// event is r's state as something to report, keyed so that one stop, one
// silence or one disappearance is reported once: ok is false for working,
// waiting and unknown.
func event(r Row) (Mark, bool) {
	switch r.State {
	case Stopped:
		return Mark{Stop: r.StopAt.UnixNano()}, true
	case Silent:
		return Mark{Silent: r.Activity.UnixNano()}, true
	case LongWait:
		return Mark{Waited: r.waitFrom().UnixNano()}, true
	case Gone:
		return Mark{Gone: r.Current}, true
	}
	return Mark{}, false
}

// reported says whether r's current event is marked.
func (m Marks) reported(r Row) bool {
	e, ok := event(r)
	if !ok {
		return false
	}
	got := m[r.SessionID]
	switch r.State {
	case Stopped:
		return got.Stop == e.Stop
	case Silent:
		return got.Silent == e.Silent
	case LongWait:
		// A claim of an older wait than the stored one is no new report.
		return got.Waited >= e.Waited
	}
	return got.Gone == e.Gone
}

// set marks r's current event, claimed at now.
func (m Marks) set(r Row, now time.Time) {
	e, _ := event(r)
	got := m[r.SessionID]
	switch r.State {
	case Stopped:
		got.Stop = e.Stop
	case Silent:
		got.Silent = e.Silent
	case LongWait:
		got.Waited = e.Waited
	case Gone:
		got.Gone, got.GoneAt = e.Gone, now.UnixNano()
	}
	m[r.SessionID] = got
}

// supersede drops from r's marks what r, seen live in a
// snapshot taken at observed, proves is over: a stop or a silence that activity newer than it
// followed, a disappearance claimed before the snapshot. A mark newer than
// what the snapshot saw (another watch claimed it since) stays, and so does
// one the same activity still stands behind. It says whether it changed m.
func (m Marks) supersede(r Row, observed time.Time) bool {
	got, ok := m[r.SessionID]
	if !ok {
		return false
	}
	was := got
	if !r.Activity.IsZero() {
		at := r.Activity.UnixNano()
		if got.Stop != 0 && at > got.Stop {
			got.Stop = 0
		}
		if got.Silent != 0 && at > got.Silent {
			got.Silent = 0
		}
		if got.Waited != 0 && at > got.Waited {
			got.Waited = 0 // a write after the wait began: it is another wait now
		}
	}
	if got.Gone != "" && observed.UnixNano() > got.GoneAt {
		got.Gone, got.GoneAt = "", 0
	}
	if got == was {
		return false
	}
	if got == (Mark{}) {
		delete(m, r.SessionID)
	} else {
		m[r.SessionID] = got
	}
	return true
}

// MarkStore keeps the marks across watches. Load reads them; Update locks
// them (giving up when ctx ends), reads the stored ones afresh, calls fn, and
// writes them back when fn says it changed them, so concurrent watches never
// lose each other's marks. A nil map read from the store is an empty one.
type MarkStore interface {
	Load() (Marks, error)
	Update(ctx context.Context, fn func(Marks) bool) error
}

// Options are qm watch's: the names to watch (none: every worker), how long
// to wait at most (0: no limit), counted from Start (zero: the first call of
// Now), and how often to check.
type Options struct {
	Names []string
	// Prefixes are the project's worker-name prefixes (up.Prefixes): a bare
	// name in Names also means PREFIX-name.
	Prefixes []string
	Timeout  time.Duration
	Start    time.Time
	Interval time.Duration
	// WaitStart is how long a named worker already reported stopped is waited
	// for to work again (0: not waited for); it counts from Start and the
	// timeout caps it.
	WaitStart time.Duration
	// Checkin is how long a watch with no event waits, counted from Start,
	// before it prints a check-in of the workers still unfinished and ends
	// (0: no check-in); the timeout caps it.
	Checkin time.Duration
	// DoneReminder is how long a worker must have been stopped, and reported,
	// for the watch to name the command that closes it (0: never). It is a line
	// of text, no event.
	DoneReminder time.Duration
	// WorkersQuiet is the config's worker.quiet: whether a worker whose
	// Record has no choice is quiet (its row's count cleared, Seen).
	WorkersQuiet bool
}

// Deps is what a watch reads and writes through. Snapshot, the marks and
// Notify get a context that ends at an interrupt and at the timeout.
type Deps struct {
	Snapshot func(ctx context.Context) (Snapshot, error)
	Now      func() time.Time
	Sleep    func(ctx context.Context, d time.Duration) error
	Marks    MarkStore
	// Tint gives a worker's tab the tint of the worker's state, as read at
	// observed; nil tints nothing. A tab that is closed or the owner's is no
	// error; one that must not be tinted now (another session in front, a newer
	// word by another qm) is ErrNotNow.
	Tint func(ctx context.Context, r Row, observed time.Time) error
	// Tints keeps what was tinted (Mark.Tint), apart from Marks: its lock is
	// held while a watch tints, and a report must not wait for that.
	Tints MarkStore
	// Panel starts a look at qm's page in agterm's sidebar after each check
	// (nil: never), and does not wait for it.
	Panel func()
	// List keeps the project's sidebar list in agterm, after the tints of each
	// check, so a list lost with a closed window comes back; nil keeps none. It
	// bounds itself.
	List func(ctx context.Context) error
	// Seen clears the unseen count of the agterm rows of quiet workers, at
	// each look but the last (nil: never), until ctx ends; it fails silently.
	Seen func(ctx context.Context, rows []Row)
	// Doing says what a worker is doing now, as a tool's name and a short
	// target (both may be ""); nil says nothing. It is asked at a check-in
	// only, for the workers it lists.
	Doing func(r Row) (tool, target string)
	// Questions reads the project's questions (questions.List); nil reads
	// none. A watch by name never calls it. It must give up when ctx ends.
	Questions func(ctx context.Context) ([]questions.Question, error)
	// Answers keeps the marks of the answers reported (Mark.Answered), apart
	// from Marks: a watch of an older qm rewrites Marks without that field.
	// Nil keeps them in Marks.
	Answers MarkStore
	// Told reads the project's told marks (questions.Told): which answers
	// and set-asides of workers' questions were told, and by whom (#186).
	// Nil reads none.
	Told func(ctx context.Context) (questions.ToldMarks, error)
	// Waiter says whether a qm questions wait of the worker named name
	// runs (questions.WaiterRuns). Nil: none runs.
	Waiter func(name string) bool
	// ClaimTold claims a told mark for the watch (questions.ClaimTold with
	// ByWatch) before it reports a worker's question as the coordinator's,
	// so a waiter and the watch never both tell it; holder is who holds the
	// mark. Nil claims nothing.
	ClaimTold func(ctx context.Context, key string, stamp int64) (claimed bool, holder string, err error)
	// Notify sends an event line through the user's notifier.
	Notify func(ctx context.Context, text string) error
	Home   string
	Out    io.Writer
	Err    io.Writer
}

// Sleep waits d or until ctx ends.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// errTimeout ends a watch at --timeout.
var errTimeout = errors.New("timeout")

// Run watches the workers until one of them stops, goes silent or goes away
// (design 5): each stop, silence and disappearance is reported once, by the
// first watch that sees it, whether it happened before the watch began or
// during it. It returns ctx's error when interrupted, never nil after an
// interrupt; an ErrUnknownName error for a name the project has no worker
// of.
func Run(ctx context.Context, o Options, d Deps) error {
	_, err := RunWhy(ctx, o, d)
	return err
}

// Why a watch ended without an error, as RunWhy says it.
const (
	WhyEvent   = "an event was reported"
	WhyCheckin = "check-in"
	WhyNothing = "nothing left to wait for"
	WhyTimeout = "timeout"
)

// RunWhy is Run that also says why the watch ended: one of the Why
// constants when err is nil, "" otherwise.
func RunWhy(ctx context.Context, o Options, d Deps) (why string, err error) {
	w := &watcher{o: o, d: d}
	err = w.run(ctx)
	if err != nil {
		return "", err
	}
	return w.why, nil
}

func (w *watcher) run(ctx context.Context) error {
	o, d := w.o, w.d
	start := o.Start
	if start.IsZero() {
		start = d.Now()
	}
	w.start = start
	var reliable []Row // the last membership a working process list gave
	for first := true; ; first = false {
		if !first {
			if err := w.sleep(ctx, start); err != nil {
				return w.end(ctx, err)
			}
		}
		observed := d.Now()
		s, err := w.snapshot(ctx, start)
		if err != nil {
			// The first snapshot, an interrupt or the timeout ends the
			// watch; a later failure is printed and the next check tries
			// again.
			if first || ctx.Err() != nil || errors.Is(err, errTimeout) {
				return w.end(ctx, err)
			}
			_, _ = fmt.Fprintf(d.Err, "qm watch: %s\n", plain.Text(err.Error()))
			continue
		}
		rows := s.Rows
		if s.Note != "" {
			w.note(s.Note)
			if reliable != nil {
				// A failed process list says nothing about who the workers
				// are: keep the last membership, its states unknown.
				rows = make([]Row, len(reliable))
				for i, r := range reliable {
					r.State, r.HasSince = Unknown, false
					rows[i] = r
				}
			}
		} else {
			reliable = rows
		}
		if first {
			if err := w.resolveNames(rows); err != nil {
				return err
			}
		}
		rows = w.pick(rows)
		// The marks, their lock and the notifier run under the one deadline
		// of the whole watch.
		lctx, cancel := w.bound(ctx, start)
		done, err := w.step(lctx, rows, s.Problems, observed, first)
		cancel()
		if err == nil {
			w.tint(ctx, rows, observed) // after the report, so it delays none
			if w.d.Panel != nil {
				w.d.Panel()
			}
			if !done { // the last look ends the watch at once
				w.list(ctx, start)
				w.seen(ctx, rows, start)
			}
		}
		if err != nil {
			return w.end(ctx, err)
		}
		if done {
			return nil
		}
	}
}

// step is one check's work on rows and the project's problems: it clears the
// marks live workers supersede, and reports the events it claims. done says
// the watch is over (something was reported, or nothing is left to wait for).
// An error is ctx's (an interrupt, or the timeout as errTimeout).
func (w *watcher) step(ctx context.Context, rows []Row, problems []Problem, observed time.Time, first bool) (done bool, err error) {
	marks, err := w.d.Marks.Load()
	if err != nil {
		_, _ = fmt.Fprintf(w.d.Err, "qm watch: marks not read: %s\n", plain.Text(err.Error()))
		marks = Marks{}
	}
	if err := w.clearLive(ctx, rows, marks, observed); err != nil {
		return false, err
	}
	// The end of ctx during the reading is seen by report, which leaves the
	// events it does not reach to the next watch.
	qs, qPending := w.readQuestions(ctx)
	if marks, err = w.d.Marks.Load(); err != nil {
		marks = Marks{}
	}
	open := openQuestions(qs)
	var answers, asides []questions.Question
	var probs []Problem
	if len(qs) > 0 || len(problems) > 0 {
		answered := marks
		if w.d.Answers != nil {
			if answered, err = w.d.Answers.Load(); err != nil {
				answered = Marks{}
			}
		}
		mine, told := w.coordinatorsQuestions(ctx, qs, rows)
		answers = newAnswers(mine, answered)
		asides = newDiscussions(mine, answered)
		probs = w.newProblems(problems, answered)
		if err := w.reportRulings(ctx, newRulings(qs, told, answered)); err != nil {
			return false, err
		}
	}
	if len(open) > 0 {
		w.waitedAnswers = true
	}
	labels := map[string]string{}
	var events []Row
	left := 0         // the workers to wait for
	alive := 0        // those that work, wait or are silent: a check-in is for them
	var stopped []Row // named workers reported stopped: waited for to start again
	for _, r := range rows {
		switch r.State {
		case Working, Waiting, LongWait, Silent, Unknown:
			// A silent worker lives, so it can still stop, go silent again or
			// go away after its silence was reported.
			left++
		}
		switch r.State {
		case Working, Waiting, LongWait, Silent:
			alive++
		}
		_, isEvent := event(r)
		switch {
		case !isEvent:
		case marks.reported(r):
			labels[r.SessionID] = "reported"
			if r.State == Stopped && len(w.o.Names) > 0 {
				stopped = append(stopped, r)
			}
		default:
			events = append(events, r)
		}
	}
	if first {
		w.print(Table(rows, labels, w.d.Home))
		if left > 0 {
			w.print(QuestionsLine(open))
		}
	}
	if len(events) > 0 || len(answers) > 0 || len(asides) > 0 || len(probs) > 0 {
		claimed, err := w.report(ctx, events)
		if err == nil {
			var n int
			n, err = w.reportAnswers(ctx, answers)
			claimed += n
		}
		if err == nil {
			var n int
			n, err = w.reportDiscussions(ctx, asides)
			claimed += n
		}
		if err == nil {
			var n int
			n, err = w.reportProblems(ctx, probs)
			claimed += n
		}
		if claimed > 0 {
			// Another watch's events are theirs; the table shows them. The
			// timeout after a report is no news: the report is the result.
			w.print(Table(rows, labels, w.d.Home))
			w.print(w.reminders(rows, labels))
			if errors.Is(err, errTimeout) {
				err = nil
			}
			w.why = WhyEvent
			return true, err
		}
		if err != nil {
			return false, err
		}
		// Every event was claimed by another watch: keep waiting for the rest.
	}
	w.trackAwaited(rows, stopped, first)
	w.awaiting = false
	if left == 0 && len(w.awaited) > 0 && w.waitingStart() {
		if first {
			w.print(fmt.Sprintf("qm watch: waiting up to %v for a stopped worker to start working\n", w.o.WaitStart))
		}
		w.awaiting = true
		return false, nil
	}
	if left == 0 && len(open) > 0 {
		// An open question is waited for like a working worker; a check-in is
		// about workers, so there is none.
		if !w.forAnswers {
			what := "no worker left to wait for"
			if first {
				what = "no worker to wait for"
			}
			w.print(fmt.Sprintf("qm watch: %s; waiting for %s\n", what, waitingForAnswers(open)))
		}
		w.forAnswers = true
		return false, nil
	}
	w.forAnswers = false
	if left == 0 && qPending {
		// No reading of the questions yet: an open one may be there.
		if !w.folderNoted {
			w.folderNoted = true
			w.print("qm watch: waiting for the question folder to be read\n")
		}
		return false, nil
	}
	if left == 0 {
		for _, r := range stopped {
			if _, ok := w.awaited[r.SessionID]; ok {
				w.print(fmt.Sprintf("qm watch: %s did not start working within %v\n", plain.Text(r.Name), w.o.WaitStart))
			}
		}
		w.print(w.reminders(rows, labels))
		switch {
		case first:
			w.print("qm watch: no worker to wait for\n")
		case w.waitedAnswers:
			w.print("qm watch: no worker or open question left to wait for\n")
		default:
			w.print("qm watch: no worker left to wait for\n")
		}
		w.why = WhyNothing
		return true, nil
	}
	if alive > 0 && w.checkinDue() {
		// The timeout caps the check-in: past it the watch ends as a timeout.
		if left, ok := w.left(w.start); ok && left <= 0 {
			return false, nil
		}
		w.print(w.checkin(rows, labels) + QuestionsLine(open) + w.reminders(rows, labels))
		w.why = WhyCheckin
		return true, nil
	}
	return false, nil
}

// checkinDue says whether the watch's own clock is past its check-in time.
func (w *watcher) checkinDue() bool {
	return w.o.Checkin > 0 && w.d.Now().Sub(w.start) >= w.o.Checkin
}

// checkin is the check-in text for the unfinished rows among rows: it is no
// event, so it marks nothing and tells no notifier.
func (w *watcher) checkin(rows []Row, labels map[string]string) string {
	var open []Row
	for _, r := range rows {
		switch r.State {
		case Working, Waiting, LongWait, Silent, Unknown:
			open = append(open, r)
		}
	}
	return Checkin(open, labels, w.d.Now(), w.o.Checkin, w.d.Doing)
}

// trackAwaited keeps the workers waited for to start: at the first check the
// named ones reported stopped (when WaitStart allows); later it drops each
// that is no longer stopped with the same stop, since it started, or stopped
// again.
func (w *watcher) trackAwaited(rows, stopped []Row, first bool) {
	if first {
		w.awaited = map[string]int64{}
		if w.o.WaitStart > 0 {
			for _, r := range stopped {
				w.awaited[r.SessionID] = r.StopAt.UnixNano()
			}
		}
		return
	}
	for id, at := range w.awaited {
		if !slices.ContainsFunc(stopped, func(r Row) bool { return r.SessionID == id && r.StopAt.UnixNano() == at }) {
			delete(w.awaited, id)
		}
	}
}

// waitStartLeft is the time left to wait for a stopped worker to start.
func (w *watcher) waitStartLeft() time.Duration {
	return w.o.WaitStart - w.d.Now().Sub(w.start)
}

// waitingStart says whether the wait for a stopped worker to start goes on.
func (w *watcher) waitingStart() bool { return w.waitStartLeft() > 0 }

// bound is ctx limited to the time left to the timeout.
func (w *watcher) bound(ctx context.Context, start time.Time) (context.Context, context.CancelFunc) {
	if left, ok := w.left(start); ok {
		return context.WithTimeout(ctx, max(left, 0))
	}
	return context.WithCancel(ctx)
}

// watcher is one run's state.
type watcher struct {
	o     Options
	d     Deps
	start time.Time
	noted bool
	// orphans are this look's workers' set-asides told to an asker that is
	// gone: the coordinator's now, though a waiter claimed them (#186).
	orphans map[string]bool
	// awaited: named workers reported stopped at the first check, by session id
	// (their stop's time), still waited for to start; awaiting says the last
	// check kept waiting for one.
	awaited  map[string]int64
	awaiting bool
	tints    tinter
	// listNoted: a failure to keep the sidebar list was noted; it is not tried
	// again before listRetry.
	listNoted bool
	listRetry time.Time
	// qNoted: a failed reading of the questions was noted; lastQs is the last
	// good reading; forAnswers: the last check waited for answers alone;
	// waitedAnswers: a check of this watch saw an open question.
	qNoted        bool
	qKnown        bool // a reading of the questions came
	folderNoted   bool
	lastQs        []questions.Question
	forAnswers    bool
	waitedAnswers bool
	// why: why the watch ended, when it ended without an error (RunWhy).
	why string
}

// left is the time to the timeout; ok is false without one.
func (w *watcher) left(start time.Time) (time.Duration, bool) {
	if w.o.Timeout <= 0 {
		return 0, false
	}
	return w.o.Timeout - w.d.Now().Sub(start), true
}

func (w *watcher) sleep(ctx context.Context, start time.Time) error {
	wait := w.o.Interval
	if left, ok := w.left(start); ok {
		if left <= 0 {
			return errTimeout
		}
		wait = min(wait, left)
	}
	if w.awaiting {
		if left := w.waitStartLeft(); left > 0 {
			wait = min(wait, left)
		}
	}
	if w.o.Checkin > 0 {
		if left := w.o.Checkin - w.d.Now().Sub(start); left > 0 {
			wait = min(wait, left)
		}
	}
	return w.d.Sleep(ctx, wait)
}

// snapshot reads one snapshot under ctx and the time left to the timeout.
func (w *watcher) snapshot(ctx context.Context, start time.Time) (Snapshot, error) {
	sctx := ctx
	if left, ok := w.left(start); ok {
		if left <= 0 {
			return Snapshot{}, errTimeout
		}
		var cancel context.CancelFunc
		sctx, cancel = context.WithTimeout(ctx, left)
		defer cancel()
	}
	s, err := w.d.Snapshot(sctx)
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	if err != nil && errors.Is(err, context.DeadlineExceeded) && w.o.Timeout > 0 {
		return Snapshot{}, errTimeout
	}
	return s, err
}

// end turns the error that ended a watch into its result: an interrupt
// stays an error, the timeout is a quiet success.
func (w *watcher) end(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errTimeout) {
		w.print(fmt.Sprintf("qm watch: timeout after %v; no change\n", w.o.Timeout))
		w.why = WhyTimeout
		return nil
	}
	return err
}

// resolveNames makes each watched name the full name of a worker: a bare name
// is read with the project's prefixes in front (up.ResolveName), and an
// ambiguous one is refused. Then it fails on a name no worker has.
func (w *watcher) resolveNames(rows []Row) error {
	if len(w.o.Names) == 0 {
		return nil
	}
	existing := make([]up.NamedWorker, len(rows))
	for i, r := range rows {
		cwd := r.Cwd
		existing[i] = up.NamedWorker{Name: r.Name, Base: r.Base, Finished: func() bool { return up.MarkedOrGone(up.Project{}, up.Candidate{Cwd: cwd}) }}
	}
	resolved := make([]string, len(w.o.Names))
	for i, n := range w.o.Names {
		full, _, err := up.ResolveName(existing, n, w.o.Prefixes)
		if err != nil {
			return err
		}
		resolved[i] = full
	}
	w.o.Names = resolved
	return w.checkNames(rows)
}

// checkNames fails on a name no worker has.
func (w *watcher) checkNames(rows []Row) error {
	for _, n := range w.o.Names {
		if !slices.ContainsFunc(rows, func(r Row) bool { return r.Name == n }) {
			return fmt.Errorf("%w %q", ErrUnknownName, n)
		}
	}
	return nil
}

// pick keeps the rows of the watched names (every row without names).
func (w *watcher) pick(rows []Row) []Row {
	if len(w.o.Names) == 0 {
		return rows
	}
	var out []Row
	for _, r := range rows {
		if slices.Contains(w.o.Names, r.Name) {
			out = append(out, r)
		}
	}
	return out
}

// note prints why states are unknown, once per watch.
func (w *watcher) note(s string) {
	if !w.noted {
		w.noted = true
		w.print(fmt.Sprintf("note: worker states unknown: %s\n", s))
	}
}

// clearLive drops, from the marks of the live workers (working, waiting,
// silent), what their newer activity, or being alive, supersedes (Marks.supersede). The comparison is made
// on the marks as they are under the lock, not on the ones loaded earlier. A
// store failure is printed; only the end of ctx is returned, as errTimeout
// (the deadline) or ctx's error.
func (w *watcher) clearLive(ctx context.Context, rows []Row, marks Marks, observed time.Time) error {
	var back []Row
	for _, r := range rows {
		if _, ok := marks[r.SessionID]; ok && (r.State == Working || r.State == Waiting || r.State == LongWait || r.State == Silent) {
			back = append(back, r)
		}
	}
	if len(back) == 0 {
		return nil
	}
	err := w.d.Marks.Update(ctx, func(m Marks) bool {
		changed := false
		for _, r := range back {
			if m.supersede(r, observed) {
				changed = true
			}
		}
		return changed
	})
	return w.stored(ctx, err)
}

// stored says what a marks failure means: nil, or the end of ctx; any other
// failure is printed and nil.
func (w *watcher) stored(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctxEnd(ctx)
	}
	_, _ = fmt.Fprintf(w.d.Err, "qm watch: marks not saved: %s\n", plain.Text(err.Error()))
	return nil
}

// ctxEnd is why ctx ended: errTimeout for its deadline, else its error. An
// interrupt of the parent context shows through w.end.
func ctxEnd(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errTimeout
	}
	return ctx.Err()
}

// report claims the events one at a time, in order: it claims an event's
// mark, prints its line and sends it through the notifier, then checks ctx
// before it claims the next, so the events it never reached stay reportable.
// An event another watch claimed first is left to that watch. It returns how
// many events this watch claimed and, when ctx ended, why.
func (w *watcher) report(ctx context.Context, events []Row) (int, error) {
	n := 0
	for _, r := range events {
		if ctx.Err() != nil {
			return n, ctxEnd(ctx)
		}
		if left, ok := w.left(w.start); ok && left <= 0 {
			return n, errTimeout // the watch's clock, which ctx's deadline follows
		}
		claimed := false
		err := w.d.Marks.Update(ctx, func(m Marks) bool {
			if m.reported(r) {
				return false
			}
			m.set(r, w.d.Now())
			claimed = true
			return true
		})
		if err != nil {
			if ctx.Err() != nil {
				return n, ctxEnd(ctx)
			}
			// Unsaved, the marks cannot stop a second report: better twice
			// than never.
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: marks not saved: %s\n", plain.Text(err.Error()))
			claimed = true
		}
		if !claimed {
			continue
		}
		n++
		w.print(w.line(r) + "\n")
		if err := w.d.Notify(ctx, notice(r)); err != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintf(w.d.Err, "qm watch: %s\n", plain.Text(err.Error()))
		}
	}
	if ctx.Err() != nil {
		return n, ctxEnd(ctx)
	}
	return n, nil
}

// line is an event's local line, with the handoff note's path.
func (w *watcher) line(r Row) string {
	r.Name, r.Handoff = plain.Line(r.Name), plain.Line(r.Handoff)
	var s string
	switch r.State {
	case Stopped:
		s = fmt.Sprintf("%s stopped %s ago", r.Name, Duration(r.Since))
	case Silent:
		return fmt.Sprintf("%s silent for %d min", r.Name, int(r.Since/time.Minute))
	case LongWait:
		return waitedText(r)
	default:
		s = r.Name + " gone"
	}
	if r.Handoff != "" {
		s += "; handoff note: " + Tilde(r.Handoff, w.d.Home)
	}
	return s
}

// notice is an event as the notifier gets it: the worker's name and state,
// never a path or the project.
func notice(r Row) string {
	r.Name = plain.Line(r.Name)
	var s string
	switch r.State {
	case Stopped:
		s = r.Name + " stopped"
	case Silent:
		return fmt.Sprintf("%s silent for %d min", r.Name, int(r.Since/time.Minute))
	case LongWait:
		return waitedText(r)
	default:
		s = r.Name + " gone"
	}
	if r.Handoff != "" {
		s += "; handoff note written"
	}
	return s
}

// waitedText is a long wait as an event's text: it is no silence, the worker
// waits on a task of its own. r.Name is already plain.
func waitedText(r Row) string {
	return fmt.Sprintf("%s waited %d min on its own task", r.Name, int(r.Since/time.Minute))
}

// reminders is one line for each worker that stopped, was reported, has stayed
// stopped for longer than Options.DoneReminder and is still among the project's
// unfinished workers (a worker marked done is not in rows), with the command
// that closes it. It is no event: it marks nothing and wakes nobody, and it
// reads no network. "" when there is none.
func (w *watcher) reminders(rows []Row, labels map[string]string) string {
	if w.o.DoneReminder <= 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range rows {
		if r.State != Stopped || labels[r.SessionID] != "reported" || r.Since <= w.o.DoneReminder {
			continue
		}
		// The command is for a shell: only a name qm itself could have given, and
		// that no other worker of the project shares (qm up done would pick the
		// newer one), is written into it.
		if !spawn.ValidName(r.Name) || countNamed(rows, r.Name) != 1 {
			continue
		}
		name := r.Name
		fmt.Fprintf(&b, "qm watch: %s stopped %s ago and is still open: `qm up done %s` closes it once its work is accepted (`qm finish %s` once its pull request is merged)\n", name, Duration(r.Since), name, name)
	}
	return b.String()
}

// countNamed is how many of rows are named name.
func countNamed(rows []Row, name string) int {
	n := 0
	for _, r := range rows {
		if r.Name == name {
			n++
		}
	}
	return n
}

func (w *watcher) print(s string) { _, _ = io.WriteString(w.d.Out, s) }
