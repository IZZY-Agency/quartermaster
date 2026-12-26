package up

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// Terminals lists and closes terminal sessions by launcher (agterm, tmux),
// whichever launcher qm would pick now.
type Terminals interface {
	// Sessions lists launcher's sessions: under agterm every tab of every
	// window (workspaceName, the project's saved workspace, is a label
	// there), with an error matching launch.ErrPartial beside the tabs read
	// when a window was not read; under tmux the windows of the tmux session
	// called workspaceName.
	Sessions(ctx context.Context, launcher, workspaceName string) ([]launch.SessionRef, error)
	// PaneRuns says whether listed tmux window ref (of one pane) runs
	// session sessionID's process in its foreground.
	PaneRuns(ctx context.Context, ref launch.SessionRef, sessionID string) (bool, error)
	Close(ctx context.Context, ref launch.SessionRef) error
}

// Untinter is a Terminals that takes qm's tint off agterm tabs, by their ids.
// A failure is its own to tell: it never stops Down.
type Untinter interface {
	Untint(ctx context.Context, ids []string)
}

// untint takes qm's tint off the agterm tabs among refs, when terms can. A
// tab that is closed next is cleared too: which ones stay open is not known
// before their close, and the close of the coordinator's tab may end qm.
func untint(ctx context.Context, terms Terminals, refs map[string]launch.SessionRef) {
	u, ok := terms.(Untinter)
	if !ok {
		return
	}
	var ids []string
	for _, r := range refs {
		if r.Launcher == "agterm" && r.ID != "" && !slices.Contains(ids, r.ID) {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	u.Untint(ctx, ids)
}

// Down ends the project's run (spec 5.7, qm down): it sets p.DownAt and saves
// the state, logs a kind "up", action "down" Record for every session in
// steps that is not skipped (with its context and last activity), then,
// unless keepOpen, closes the workers' terminal sessions and the
// coordinator's last, so a coordinator that runs qm down itself ends it only
// after the rest. The state is saved before anything is closed. A skipped
// session (finished, untrusted) that still has a recorded terminal session
// is closed too, with no Record.
//
// Before closing, Down lists agterm's tabs (in every window: a tab is found
// by its id wherever it is) or the project's tmux session once per launcher
// and again right before each close, and closes only a recorded session
// still listed, through the listed ref: a tmux window id restarts with the
// server, so an id alone may name a window of another tmux session. A
// recorded session the listing no longer shows is dropped from p.Sessions,
// whatever session it belongs to. A listing that fails closes nothing of
// that launcher (the Outcome's Err). A partial agterm listing (a window not
// read) closes the tabs it shows; one it does not show is not known, never
// gone: it is neither closed nor dropped, and the Outcome's Err says why. A session the launcher says is gone (launch.ErrGone) is
// not an error; a failed close is the Outcome's Err and the rest go on. A
// closed session is dropped from p.Sessions. A nil terms closes nothing.
//
// A running session's terminal session is closed only when it runs that
// session (closable): an agterm tab whose foreground is it, a tmux window
// of one pane whose foreground is its process (Terminals.PaneRuns, read
// right before the close). A recorded session whose Claude session is not running (any
// step but a leave) is closed only when the listing marks it Idle: an idle shell
// (agterm), or a dead or shell pane alone in its window (tmux). Since a
// reused or adopted tab outlives its session, it may run something else by
// now: then it is left open, its ref dropped, and the Outcome's Ref carries
// the Warning LeftOpen. So is a tmux window that was moved, renamed or linked
// into another tmux session by hand (IsLeftOpen, with why).
// p.Closed holds the sessions closed, and those known not to run; a running
// one left open is not in it.
//
// The recorded agterm tabs lose qm's tint (Untinter) once DownAt is saved,
// with keepOpen too, and a tab left open again once it is no longer recorded,
// so a qm watch that still saw it recorded leaves no tint on it.
// The caller holds the project's Lock. Outcome.Ref is the terminal session
// closed ("" ID when there was none); a skipped step has an Outcome only
// when it was closed or failed to close.
func Down(ctx context.Context, p *Project, steps []Step, terms Terminals, keepOpen bool) []Outcome {
	now := time.Now().UTC()
	before := p.earlierCloses(steps) // for a tab not known, which keeps its marker
	p.markClosed(steps, now, !keepOpen && terms != nil)
	p.DownAt = now
	// agterm is listed before the first save, so a tab not known (a partial
	// listing does not show it) never gets this run's marker, even when qm
	// is interrupted before the closes. tmux is listed where it always was,
	// after the save.
	var listed map[string]map[string]launch.SessionRef
	var listErr map[string]error
	if !keepOpen && terms != nil {
		var partial map[string]map[string]launch.SessionRef
		listed, listErr, partial, _ = listRecorded(ctx, p, terms, func(l string) bool { return l == "agterm" })
		for id, ref := range p.Sessions {
			if notKnownRef(ref, partial) {
				p.keepMarker(id, before)
			}
		}
	}
	var outs []Outcome
	for _, s := range steps {
		if s.Action == Skip {
			continue
		}
		o := Outcome{Step: s}
		if err := declog.Append(downRecord(p, s, now)); err != nil {
			o.Err = fmt.Errorf("%s: down Record not logged: %w", s.Name, err)
		}
		outs = append(outs, o)
	}
	saveFailed := func(err error) {
		for i := range outs {
			outs[i].Err = errors.Join(outs[i].Err, fmt.Errorf("the project was not saved: %w", err))
		}
	}
	if err := Save(*p); err != nil {
		saveFailed(err)
	}
	if terms == nil {
		return outs
	}
	untint(ctx, terms, p.Sessions)
	if keepOpen {
		return outs
	}
	others, othersErr, _, _ := listRecorded(ctx, p, terms, func(l string) bool { return l != "agterm" })
	maps.Copy(listed, others)
	maps.Copy(listErr, othersErr)
	// A tmux window moved to another session or renamed by hand is no longer
	// listed as the recorded one: it is left open, and said so.
	moved := map[string]launch.SessionRef{}
	for id, ref := range p.Sessions {
		byID, ok := listed[ref.Launcher]
		if l, there := byID[ref.ID]; !ok || there && sameWindow(ref, l) {
			continue
		}
		if why := movedWhy(ctx, terms, p.Workspace, ref); why != "" {
			moved[id] = leftRef(ref, why)
		}
	}
	changed := pruneUnlisted(p, listed, nil)
	// Skipped sessions that still have a terminal session join the closing.
	for _, s := range steps {
		if ref, ok := p.Sessions[s.SessionID]; s.Action == Skip && ok && ref.ID != "" {
			outs = append(outs, Outcome{Step: s})
		} else if ref, ok := moved[s.SessionID]; s.Action == Skip && ok {
			outs = append(outs, Outcome{Step: s, Ref: ref})
		}
	}
	// Workers first, the coordinator last.
	slices.SortStableFunc(outs, func(a, b Outcome) int {
		return cmp.Compare(rank(b.Step.Role), rank(a.Step.Role))
	})
	for i := range outs {
		id := outs[i].Step.SessionID
		ref, ok := p.Sessions[id]
		if !ok || ref.ID == "" {
			if left, was := moved[id]; was {
				outs[i].Ref = left
			}
			continue
		}
		if err := listErr[ref.Launcher]; err != nil {
			outs[i].Err = errors.Join(outs[i].Err, fmt.Errorf("%s: %s %s not closed: %s: %w", outs[i].Step.Name, ref.Launcher, ref.ID, notListed(p, ref, err, false), err))
			continue
		}
		// The workspace is listed again right before this close (as qm up
		// does a stale window): the first listing was read before the earlier
		// closes, and a pane split or a job started meanwhile would die with
		// the window. A window that is no longer the recorded one is gone.
		l, found, err := relisted(ctx, p, ref, terms)
		if err != nil {
			outs[i].Err = errors.Join(outs[i].Err, fmt.Errorf("%s: %s %s not closed: %s: %w", outs[i].Step.Name, ref.Launcher, ref.ID, notListed(p, ref, err, true), err))
			if errors.Is(err, launch.ErrPartial) {
				// Not known: it is not recorded as closed by this qm down.
				p.keepMarker(id, before)
				changed = true
			}
			continue
		}
		if !found {
			if why := movedWhy(ctx, terms, p.Workspace, ref); why != "" {
				outs[i].Ref = leftRef(ref, why)
			}
			p.drop(id)
			changed = true
			continue
		}
		leaves := outs[i].Step.Action == Leave && closable(outs[i].Step, l)
		if leaves {
			// Saved before its close: a coordinator that runs qm down itself
			// ends with its own tab, closed last, and saves nothing after.
			// A failed save is reported by the one after the closes.
			p.Closed[id] = now
			_ = Save(*p)
		}
		// Not closed after all: it is not recorded as closed.
		reopen := func() {
			if leaves {
				delete(p.Closed, id)
				changed = true
			}
		}
		runs := true
		if closable(outs[i].Step, l) && outs[i].Step.Action == Leave && l.Launcher == "tmux" {
			// Right before the close: the window's pane still runs the
			// session in its foreground, not a job started there since.
			runs, err = terms.PaneRuns(ctx, l, id)
			if errors.Is(err, launch.ErrGone) {
				// Closed or moved by hand meanwhile.
				reopen()
				if why := movedWhy(ctx, terms, p.Workspace, ref); why != "" {
					outs[i].Ref = leftRef(ref, why)
				}
				p.drop(id)
				changed = true
				continue
			}
			if err != nil {
				reopen()
				outs[i].Err = errors.Join(outs[i].Err, fmt.Errorf("%s: tmux %s not closed: the foreground of its pane not read: %w", outs[i].Step.Name, ref.ID, err))
				continue
			}
		}
		if !runs || !closable(outs[i].Step, l) {
			reopen()
			outs[i].Ref = stored(ref)
			outs[i].Ref.Warning = LeftOpen
			if l.Linked {
				outs[i].Ref = leftRef(ref, launch.LinkedWhy)
			}
			p.drop(id)
			changed = true
			if ref.Launcher == "agterm" {
				_ = Save(*p) // saved again, with its error, at the end
				untint(ctx, terms, map[string]launch.SessionRef{id: ref})
			}
			continue
		}
		err = terms.Close(ctx, l)
		if c := (*launch.ChangedError)(nil); errors.As(err, &c) {
			reopen()
			outs[i].Ref = leftRef(ref, c.Why)
			p.drop(id)
			changed = true
			continue
		}
		if err != nil && !errors.Is(err, launch.ErrGone) {
			reopen()
			outs[i].Err = errors.Join(outs[i].Err, fmt.Errorf("%s: close %s %s: %w", outs[i].Step.Name, ref.Launcher, ref.ID, err))
			continue
		}
		outs[i].Ref = stored(ref)
		p.Closed[id] = now
		p.drop(id)
		changed = true
	}
	if changed {
		if err := Save(*p); err != nil {
			saveFailed(err)
		}
	}
	return outs
}

// markClosed sets p.Closed as qm down saves it before it closes anything: no
// running session is in it yet (Down adds each right before its close), and,
// when qm down closes (not --keep-open), each one known not to run is. What
// an earlier qm down closed stays, also one of an older qm, which recorded
// only when it ran (p.DownAt, still the earlier one here).
func (p *Project) markClosed(steps []Step, now time.Time, closes bool) {
	older := p.Closed == nil && !p.DownAt.IsZero()
	if p.Closed == nil {
		p.Closed = map[string]time.Time{}
	}
	for _, s := range steps {
		switch {
		case s.Action == Leave:
			delete(p.Closed, s.SessionID)
		case closes && !s.MaybeLive:
			p.Closed[s.SessionID] = now
		case older && !s.Started.After(p.DownAt):
			p.Closed[s.SessionID] = p.DownAt
		}
	}
}

// earlierCloses are the close markers p had before this qm down, by session
// id, for the steps about to be recorded: p.Closed, or for the state of an
// older qm (DownAt and no Closed) DownAt for each session started before it,
// as closedByDown reads them.
func (p *Project) earlierCloses(steps []Step) map[string]time.Time {
	if p.Closed != nil || p.DownAt.IsZero() {
		return maps.Clone(p.Closed)
	}
	out := map[string]time.Time{}
	for _, s := range steps {
		if !s.Started.After(p.DownAt) {
			out[s.SessionID] = p.DownAt
		}
	}
	return out
}

// keepMarker gives session id the close marker it had before this qm down
// (before), none when it had none: its tab is not known, so this run does
// not record it as closed.
func (p *Project) keepMarker(id string, before map[string]time.Time) {
	if at, had := before[id]; had {
		p.Closed[id] = at
	} else {
		delete(p.Closed, id)
	}
}

// notKnownRef says whether recorded agterm tab ref is not known after the
// first listing: a partial listing (a window not read) does not show it. A
// listing that failed outright keeps the rule qm down always had: a session
// known not to run is recorded as closed (closed_test.go, "no listing").
func notKnownRef(ref launch.SessionRef, partial map[string]map[string]launch.SessionRef) bool {
	if ref.Launcher != "agterm" || ref.ID == "" {
		return false
	}
	byID, ok := partial[ref.Launcher]
	_, shown := byID[ref.ID]
	return ok && !shown
}

// ClearDown forgets what qm down recorded, for a qm up that restores p. It
// reports whether there was anything to forget, which the caller then saves.
func (p *Project) ClearDown() bool {
	had := !p.DownAt.IsZero() || p.Closed != nil
	p.DownAt, p.Closed = time.Time{}, nil
	return had
}

// relisted lists recorded session rec's launcher again and returns the
// listed window that is rec (same id, and for tmux the same name), found false
// when none is. A partial agterm listing that does not show rec is its error
// (matching launch.ErrPartial): rec is not known, never gone.
func relisted(ctx context.Context, p *Project, rec launch.SessionRef, terms Terminals) (l launch.SessionRef, found bool, err error) {
	refs, err := terms.Sessions(ctx, rec.Launcher, p.Workspace)
	if err != nil && !errors.Is(err, launch.ErrPartial) {
		return l, false, err
	}
	for _, r := range refs {
		if r.ID == rec.ID && (r.Launcher == "" || r.Launcher == rec.Launcher) && sameWindow(rec, r) {
			r.Launcher = rec.Launcher
			return r, true, nil
		}
	}
	return l, false, err
}

// notListed says why recorded session rec could not be looked for (err, from
// its launcher's listing; again: the listing right before its close): agterm
// not read, or the tab not among the windows read; the tmux session not read.
func notListed(p *Project, rec launch.SessionRef, err error, again bool) string {
	switch {
	case rec.Launcher == "tmux" && again:
		return "the workspace " + p.Workspace + " was not listed again"
	case rec.Launcher == "tmux":
		return "the workspace " + p.Workspace + " was not listed"
	case errors.Is(err, launch.ErrPartial):
		return "not found, and not every agterm window was read, so whether it is still open is not known"
	case again:
		return rec.Launcher + " was not listed again"
	}
	return rec.Launcher + " was not listed"
}

// LeftOpen is the warning on a terminal session qm down leaves open.
const LeftOpen = leftOpen + "it now runs something else"

const leftOpen = "left open: "

// IsLeftOpen says whether warning, an Outcome's Ref.Warning, says that Down
// left the terminal session open, and why.
func IsLeftOpen(warning string) bool { return strings.HasPrefix(warning, leftOpen) }

// leftRef is ref with the warning that it was left open, and why.
func leftRef(ref launch.SessionRef, why string) launch.SessionRef {
	ref = stored(ref)
	ref.Warning = leftOpen + why
	return ref
}

// movedWhy says where tmux window rec, which tmux session workspace no
// longer shows as recorded, is now: moved to another tmux session, or under
// another name. "" when it is gone, or finder cannot tell (launch.Locator).
func movedWhy(ctx context.Context, finder any, workspace string, rec launch.SessionRef) string {
	f, ok := finder.(launch.Locator)
	if !ok || rec.Launcher != "tmux" || rec.ID == "" {
		return ""
	}
	rec.Workspace = workspace
	places, err := f.Locate(ctx, rec)
	if err != nil {
		return fmt.Sprintf("it is not in tmux session %s as recorded, and was not found (%v)", workspace, err)
	}
	return launch.Moved(rec, places)
}

// DownListing lists once each launcher the project's recorded sessions ran
// in, as Down does, for showing what Down will do: the listed sessions by
// launcher and id (a launcher whose listing failed is absent). A partial
// agterm listing gives the tabs it shows, and each recorded tab it does not
// show as not known (WillClose says so, and when agterm did not answer, what
// was not read); so does each recorded tab of an agterm whose listing failed,
// which Down does not close.
func DownListing(ctx context.Context, p *Project, terms Terminals) map[string]map[string]launch.SessionRef {
	listed, failed, partial, unread := listRecorded(ctx, p, terms, nil)
	if err := failed["agterm"]; err != nil {
		byID := map[string]launch.SessionRef{}
		for _, ref := range p.Sessions {
			if ref.Launcher == "agterm" && ref.ID != "" {
				byID[ref.ID] = launch.SessionRef{Launcher: "agterm", ID: ref.ID, Name: ref.Name, Warning: "not known: agterm was not listed (" + err.Error() + ")"}
			}
		}
		listed["agterm"] = byID
	}
	for l, byID := range partial {
		warning := notKnown
		if err := unread[l]; errors.Is(err, launch.ErrNoAnswer) {
			warning += " (" + err.Error() + ")"
		}
		for _, ref := range p.Sessions {
			if _, seen := byID[ref.ID]; ref.Launcher == l && ref.ID != "" && !seen {
				byID[ref.ID] = launch.SessionRef{Launcher: l, ID: ref.ID, Name: ref.Name, Warning: warning}
			}
		}
		listed[l] = byID
	}
	return listed
}

// notKnown marks, in DownListing, a recorded tab a partial listing did not
// show.
const notKnown = "not known: not every agterm window was read, so whether it is still open is not known"

// WillClose says what Down does with session ref of step s, given listed
// from DownListing: true when it closes it; false with why when it does not.
// It is a preview, read before qm down asks: Down lists again and checks
// each tab right before its close, so a tab can still change between the two
// (a window reopened, a pane split meanwhile), and Down acts on what it reads
// then, not on what was shown.
func WillClose(s Step, ref launch.SessionRef, listed map[string]map[string]launch.SessionRef) (bool, string) {
	byID, ok := listed[ref.Launcher]
	if !ok {
		return true, ""
	}
	l, there := byID[ref.ID]
	if there && strings.HasPrefix(l.Warning, "not known: ") {
		return false, l.Warning
	}
	if there && !sameWindow(ref, l) {
		return false, leftOpen + launch.Renamed(ref, l)
	}
	if !there {
		return false, "no longer listed"
	}
	if l.Linked {
		return false, leftOpen + launch.LinkedWhy
	}
	if !closable(s, l) {
		return false, LeftOpen
	}
	return true, ""
}

// closable says whether Down closes listed terminal session l of step s.
// A session that is not running: only an idle shell (Idle). A running one
// (a leave): an agterm tab only when its foreground is that session
// (runsSession), a tmux window only when it has one pane, so closing it
// ends that session alone. An agterm tab split into several panes is never
// closed: closing it would end what runs beside the session. Nor is a tmux
// window linked into another tmux session too, which would lose it.
func closable(s Step, l launch.SessionRef) bool {
	if l.Launcher == "agterm" && (l.Split || l.Companions) || l.Linked {
		return false
	}
	if s.Action != Leave {
		return l.Idle
	}
	if l.Launcher == "tmux" {
		return l.Panes == 1
	}
	return runsSession(l, s.SessionID, s.Cwd)
}

// runsSession says whether listed tab l's foreground is a claude running
// session id: its arguments name id, or name no session and the tab's folder
// is cwd.
func runsSession(l launch.SessionRef, id, cwd string) bool {
	args, ok := claudecode.IsClaude(l.Foreground)
	if !ok {
		return false
	}
	if sid, _ := claudecode.SessionOfArgs(args); sid != "" {
		return sid == id
	}
	return cwd != "" && l.Cwd != "" && realPath(l.Cwd) == realPath(cwd)
}

// RunsOther says whether listed tab l's foreground is a Claude session other
// than the one a worker is known by (ids, in folder cwd). For a worker that is
// not live every Claude session is another: one that names the worker's own
// session was resumed since the worker was read. A claude that names no
// session is a live worker's when the tab's folder is cwd.
func RunsOther(l launch.SessionRef, ids []string, cwd string, live bool) bool {
	args, ok := claudecode.ClaudeArgs(l.Foreground)
	if !ok {
		return false
	}
	if !live {
		return true
	}
	if sid, _ := claudecode.SessionOfArgs(args); sid != "" {
		return !slices.Contains(ids, sid)
	}
	return cwd == "" || l.Cwd == "" || realPath(l.Cwd) != realPath(cwd)
}

// listRecorded lists once each launcher a recorded session of p ran in (of
// them, those of says yes to; nil: all): the
// listed sessions by launcher and id, the listings that failed, and the
// partial agterm listings apart (what they do not show is not known, so
// nothing is dropped by them, and each tab is looked for again right before
// its close). unread is what each partial listing did not read.
func listRecorded(ctx context.Context, p *Project, terms Terminals, of func(launcher string) bool) (listed map[string]map[string]launch.SessionRef, failed map[string]error, partial map[string]map[string]launch.SessionRef, unread map[string]error) {
	listed = map[string]map[string]launch.SessionRef{}
	failed = map[string]error{}
	partial, unread = map[string]map[string]launch.SessionRef{}, map[string]error{}
	for _, ref := range p.Sessions {
		l := ref.Launcher
		if ref.ID == "" || listed[l] != nil || failed[l] != nil || partial[l] != nil || of != nil && !of(l) {
			continue
		}
		refs, err := terms.Sessions(ctx, l, p.Workspace)
		if err != nil && !errors.Is(err, launch.ErrPartial) {
			failed[l] = err
			continue
		}
		byID := map[string]launch.SessionRef{}
		for _, r := range refs {
			if r.ID != "" && (r.Launcher == "" || r.Launcher == l) {
				r.Launcher = l
				byID[r.ID] = r
			}
		}
		if err != nil {
			partial[l], unread[l] = byID, err
			continue
		}
		listed[l] = byID
	}
	return listed, failed, partial, unread
}

// pruneUnlisted drops from p.Sessions (remembering it in p.Dropped) every
// recorded session of a launcher listed that the listing does not show,
// except the sessions in keep. It reports whether it dropped any.
func pruneUnlisted(p *Project, listed map[string]map[string]launch.SessionRef, keep map[string]bool) bool {
	dropped := false
	for id, ref := range p.Sessions {
		byID, ok := listed[ref.Launcher]
		if !ok || keep[id] {
			continue
		}
		if l, there := byID[ref.ID]; !there || !sameWindow(ref, l) {
			p.drop(id)
			dropped = true
		}
	}
	return dropped
}

// sameWindow says whether listed session l is the recorded session rec. A
// tmux window id restarts with the tmux server, so an id may name another
// window by now: a tmux window is the same only with the same name too.
// SameTerminal says whether recorded terminal sessions a and b are one: the
// same launcher and id, and for a tmux window, whose id restarts with the
// server, the same name.
func SameTerminal(a, b launch.SessionRef) bool {
	return a.Launcher == b.Launcher && sameWindow(a, b)
}

func sameWindow(rec, l launch.SessionRef) bool {
	if rec.ID != l.ID {
		return false
	}
	if rec.Launcher == "tmux" {
		return l.Name == rec.Name
	}
	return true
}

// downRecord is the decision-log Record of step s at qm down: the session's
// context size and last activity as Detail.
func downRecord(p *Project, s Step, now time.Time) route.Record {
	detail := "no assistant activity read"
	if !s.Last.At.IsZero() {
		detail = fmt.Sprintf("context %s, last activity %s", kTokens(s.Last.Context), ago(now.Sub(s.Last.At)))
	}
	return route.Record{
		Time: now, Kind: "up", Project: p.Root, UpProject: p.ID, Action: "down",
		ClaudeSession: s.SessionID, Name: s.Name, Detail: detail, Cwd: s.Cwd, Branch: s.Branch,
	}
}
