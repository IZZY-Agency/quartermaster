package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
	"github.com/IZZY-Agency/quartermaster/internal/qpage"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// The question list in agterm (issue #139): a page row called Questions
// under the coordinator's row, kept by qm after every change to the list,
// and the same page as a floating panel. Everything here is best effort: a
// failure is one line on stderr and never fails the command that changed the
// list.

// pageRow is the name of the page row.
const pageRow = "Questions"

// pageTimeout bounds what one change to the row may take in agterm, and
// rowsTimeout what remaking every project's row may take.
var (
	pageTimeout = 8 * time.Second
	rowsTimeout = 20 * time.Second
)

// panelPercent is the floating panel's size, in percent of the pane.
const panelPercent = 80

// The page is pageFileName in pageDirName, a folder of the project's
// questions folder that holds the page alone: agterm lets the page read the
// folder it is opened with, so the question files stay outside it. The
// lock and the mailbox record sit in the questions folder.
const (
	pageDirName   = "page"
	pageFileName  = "questions.html"
	pageLockName  = ".page.lock"
	mailboxName   = ".mailbox"
	collectedName = ".collected"
)

// coordinatorTab is the agterm tab of p's coordinator, "" when p's
// coordinator does not run in agterm (or is not known).
func coordinatorTab(p up.Project) string {
	ref, ok := p.Sessions[p.Coordinator.ID]
	if p.Coordinator.ID == "" || !ok || ref.Launcher != "agterm" {
		return ""
	}
	return ref.ID
}

// pageCtl is the agterm the page commands reach: the one whose hook or
// keymap command runs qm (AGT_SOCKET), else the shell's (AGTERM_SOCKET).
func pageCtl() launch.Agterm {
	a := upAgtermCtl
	if a.Socket == "" {
		a.Socket = os.Getenv("AGT_SOCKET")
	}
	if a.Socket == "" {
		a.Socket = os.Getenv("AGTERM_SOCKET")
	}
	return a
}

// pageWarn says on stderr that the page could not be kept.
func pageWarn(stderr io.Writer, err error) {
	printErr(stderr, "qm: questions page", err)
}

// pageDir makes the project's page folder (mode 0700) and returns it, with
// the questions folder; a folder that is a link is refused.
func pageDir(project string) (qdir, pdir string, err error) {
	qdir, err = questions.EnsureDir(project)
	if err != nil {
		return "", "", err
	}
	pdir = filepath.Join(qdir, pageDirName)
	if err := os.Mkdir(pdir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", "", err
	}
	fi, err := os.Lstat(pdir)
	if err != nil {
		return "", "", err
	}
	if !fi.IsDir() {
		return "", "", fmt.Errorf("%s is not a folder (a link?)", pdir)
	}
	return qdir, pdir, nil
}

// pagePath is where the project's page is written.
func pagePath(project string) (string, error) {
	_, pdir, err := pageDir(project)
	if err != nil {
		return "", err
	}
	return filepath.Join(pdir, pageFileName), nil
}

// lockPage takes the project's page lock, so two qm commands never make two
// rows; it gives up when ctx ends.
func lockPage(ctx context.Context, project string) (unlock func(), err error) {
	qdir, _, err := pageDir(project)
	if err != nil {
		return nil, err
	}
	return questions.LockFile(ctx, filepath.Join(qdir, pageLockName))
}

// readRecord reads one of the page's small records in the project's
// questions folder: a regular file of at most 256 bytes, never waited on (a
// link or a named pipe is refused); "" when there is none.
func readRecord(project, name string) string {
	dir, err := questions.Dir(project)
	if err != nil {
		return ""
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(f, 257))
	if err != nil || len(b) > 256 {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// recordedMailbox is the mailbox the project's page last sent to ("" when
// none is recorded).
func recordedMailbox(project string) string { return readRecord(project, mailboxName) }

// recordCollected records that qm read the project's mailbox through at t.
func recordCollected(project string, t time.Time) error {
	dir, err := questions.Dir(project)
	if err != nil {
		return err
	}
	return writeAtomic(dir, dir, collectedName, []byte(t.UTC().Format(time.RFC3339Nano)+"\n"))
}

// recordMailbox records the mailbox the page sends to, under the page lock.
func recordMailbox(project, mailbox string) error {
	dir, err := questions.Dir(project)
	if err != nil {
		return err
	}
	return writeAtomic(dir, dir, mailboxName, []byte(mailbox+"\n"))
}

// chooseMailbox is where answers go: the recorded mailbox while its pane is
// still one of the coordinator's (a swap of the panes does not move it),
// else the coordinator's main pane.
func chooseMailbox(tab string, spot launch.PageSpot, recorded string) string {
	if pane, ok := strings.CutPrefix(recorded, tab+":"); ok && slices.Contains(spot.Panes, pane) {
		return recorded
	}
	return tab + ":" + spot.Panes[0]
}

// writeAtomic writes data as dir/name: a 0600 temporary file in tmpDir (on
// the same file system) renamed over it.
func writeAtomic(tmpDir, dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(tmpDir, "."+name+"-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

// pageCounts is what the page shows: how many questions wait for the owner
// (open and not in discussion), how many of those block work, and how many
// are in discussion; unread is set when a question file could not be read,
// so the counts may be short.
type pageCounts struct {
	open, blocking, discussing int
	unread                     error
}

// writePage writes project's page, with mailbox as where answers go ("" for
// nowhere), and returns its path and counts. Questions answered since the
// page was last written stay on it once more, marked answered, so the owner
// sees the answer land. It runs under the page lock.
func writePage(project, mailbox string) (string, pageCounts, error) {
	path, err := pagePath(project)
	if err != nil {
		return "", pageCounts{}, err
	}
	var since time.Time
	if fi, err := os.Lstat(path); err == nil {
		since = fi.ModTime()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", pageCounts{}, err
	}
	qs, bad := questions.List(project)
	questions.Sort(qs)
	var c pageCounts
	if len(bad) > 0 {
		c.unread = fmt.Errorf("%d question file(s) could not be read (qm questions names them)", len(bad))
	}
	for _, q := range qs {
		switch {
		case q.InDiscussion():
			c.discussing++
		case q.Waiting():
			c.open++
			if q.Blocking {
				c.blocking++
			}
		}
	}
	page, err := qpage.Render(qpage.Data{
		Project: project, Coord: mailbox, Written: time.Now().UTC().Format(time.RFC3339Nano),
		Collected: readRecord(project, collectedName),
		NoteMax:   policy.QuestionNoteMax, Questions: qpage.Items(qs, since),
	})
	if err != nil {
		return "", c, err
	}
	// Staged in the questions folder: the page's own folder only ever holds
	// the page.
	pdir := filepath.Dir(path)
	if err := writeAtomic(filepath.Dir(pdir), pdir, pageFileName, page); err != nil {
		return "", c, err
	}
	return path, c, nil
}

// rowInfo is the row's info line.
func rowInfo(c pageCounts) string {
	s := fmt.Sprintf("%d open", c.open)
	if c.open == 0 {
		s = "none open"
	}
	if c.blocking > 0 {
		s += fmt.Sprintf(", %d blocking", c.blocking)
	}
	if c.discussing > 0 {
		s += fmt.Sprintf(", %d in discussion", c.discussing)
	}
	return s
}

// syncRow brings p's page and row up to date with its questions: the page
// rewritten; the row made under the coordinator's tab when a question is
// open (reloaded when it exists), its info line the counts, marked blocked
// only while a blocking question is open; closed when none is. filed, when
// not nil, is a question just filed: a blocking one sends one notice. A
// project whose coordinator is not in agterm is left alone. Nothing selects
// the row. It ends with ctx, and within pageTimeout.
func syncRow(ctx context.Context, p up.Project, filed *questions.Question) error {
	tab := coordinatorTab(p)
	if tab == "" {
		return nil
	}
	// Every agtermctl call, and the wait for the lock, ends with ctx.
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	err := syncRowCtx(ctx, p, tab, filed)
	if err != nil && ctx.Err() != nil {
		return errors.New("agterm did not answer in time")
	}
	return err
}

func syncRowCtx(ctx context.Context, p up.Project, tab string, filed *questions.Question) error {
	unlock, err := lockPage(ctx, p.ID)
	if err != nil {
		return err
	}
	defer unlock()
	a := pageCtl()
	path, err := pagePath(p.ID)
	if err != nil {
		return err
	}
	spot, err := a.PageSpot(ctx, tab, path)
	if err != nil {
		return err
	}
	if !spot.Found {
		return errors.New("the coordinator's tab is not open in agterm")
	}
	if len(spot.Panes) == 0 {
		return errors.New("agterm names no pane for the coordinator's tab")
	}
	mailbox := chooseMailbox(tab, spot, recordedMailbox(p.ID))
	if err := recordMailbox(p.ID, mailbox); err != nil {
		return err
	}
	_, c, err := writePage(p.ID, mailbox)
	if err != nil {
		return err
	}
	errs := []error{c.unread}
	// Rows beyond the first that show the page are duplicates: closed.
	for _, extra := range spot.Rows[min(1, len(spot.Rows)):] {
		if err := a.Close(ctx, launch.SessionRef{Launcher: "agterm", ID: extra}); err != nil && !errors.Is(err, launch.ErrGone) {
			errs = append(errs, err)
		}
	}
	// A panel open on the page shows what the row shows.
	for _, panel := range spot.Panels {
		errs = append(errs, a.ReloadPage(ctx, panel))
	}
	row := ""
	if len(spot.Rows) > 0 {
		row = spot.Rows[0]
	}
	if c.open == 0 && c.discussing == 0 {
		switch {
		case c.unread != nil:
			// A question that could not be read may be open: the row stays.
			return errors.Join(errs...)
		case row == "":
			return errors.Join(errs...)
		}
		if err := a.Close(ctx, launch.SessionRef{Launcher: "agterm", ID: row}); err != nil && !errors.Is(err, launch.ErrGone) {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	if row == "" {
		if row, err = a.OpenCompanion(ctx, path, tab); err != nil {
			return errors.Join(append(errs, err)...)
		}
		errs = append(errs, a.Rename(ctx, row, pageRow))
	} else {
		errs = append(errs, a.ReloadPage(ctx, row))
	}
	if c.unread != nil {
		// The counts may be short: the line says so, and the attention mark
		// is left as it was.
		errs = append(errs, a.Info(ctx, row, rowInfo(c)+", some unread"))
	} else {
		status := "idle"
		if c.blocking > 0 {
			status = "blocked"
		}
		errs = append(errs, a.Info(ctx, row, rowInfo(c)), a.Status(ctx, row, status))
	}
	if filed != nil && filed.Blocking && filed.State == questions.StateOpen {
		errs = append(errs, a.NotifySession(ctx, row, pageRow, "A question blocks work: "+filed.Title))
	}
	return errors.Join(errs...)
}

// refreshPage is syncRow for the question commands: a failure is said on
// stderr, never returned.
func refreshPage(stderr io.Writer, p up.Project, filed *questions.Question) {
	if err := syncRow(context.Background(), p, filed); err != nil {
		pageWarn(stderr, err)
	}
	keepDock() // after the row, which the panel's first line selects
}

// refreshAllRows brings the row of every project whose coordinator is in
// agterm up to date, as after agterm relaunched (its page rows are not
// restored), within rowsTimeout in all. A failure is said on stderr.
func refreshAllRows(stderr io.Writer) {
	projects, err := up.All()
	if err != nil {
		pageWarn(stderr, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), rowsTimeout)
	defer cancel()
	for _, p := range projects {
		if coordinatorTab(p) == "" {
			continue
		}
		if ctx.Err() != nil {
			printErr(stderr, "qm: questions page of "+p.ID, errors.New("not reached: out of time"))
			continue
		}
		if err := syncRow(ctx, p, nil); err != nil {
			printErr(stderr, "qm: questions page of "+p.ID, err)
		}
	}
}

// rowsMain runs qm questions rows.
func rowsMain(args []string, stderr io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("%w: qm questions rows takes no arguments", errUsage)
	}
	refreshAllRows(stderr)
	return nil
}

// agtermSession is the agterm session qm runs for: a keymap command's or a
// hook's (AGT_SESSION_ID), else the shell's own (AGTERM_SESSION_ID).
func agtermSession() string {
	if s := os.Getenv("AGT_SESSION_ID"); s != "" {
		return s
	}
	return os.Getenv("AGTERM_SESSION_ID")
}

// panelMain runs qm questions --panel: the project of the working folder
// (as qm finish finds it), its page written and the row kept, and the page
// opened as a floating panel on the session qm runs for.
func panelMain(stderr io.Writer) error {
	session := agtermSession()
	if session == "" {
		return errors.New("--panel opens the page in agterm: run it from an agterm session or its keymap")
	}
	p, err := questionsProject()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), pageTimeout)
	defer cancel()
	synced := false
	if coordinatorTab(p) != "" {
		if err := syncRow(ctx, p, nil); err != nil {
			pageWarn(stderr, err)
		} else {
			synced = true
		}
	}
	if !synced {
		// The row could not be kept, or there is none (the coordinator is
		// not in agterm): the page is written fresh, to the mailbox last
		// known, or to none, and then says to answer from a terminal.
		mailbox := ""
		if coordinatorTab(p) != "" {
			mailbox = recordedMailbox(p.ID)
		}
		unlock, err := lockPage(ctx, p.ID)
		if err != nil {
			return err
		}
		_, _, err = writePage(p.ID, mailbox)
		unlock()
		if err != nil {
			pageWarn(stderr, err)
		}
	}
	path, err := pagePath(p.ID)
	if err != nil {
		return err
	}
	if err := pageCtl().OpenPanel(ctx, path, session, panelPercent); err != nil {
		// agterm cannot be reached: said, not failed; the terminal works.
		printErr(stderr, "qm questions --panel", err)
		printLine(stderr, "qm questions --panel: the questions are in qm questions; answer with qm answer ID")
	}
	return nil
}

// collectMain runs qm questions collect: the answers the page left in the
// coordinator pane's mailbox, each taken as untrusted data. With --hook (run
// by agterm's message hook) the project is the one whose coordinator tab is
// AGT_SESSION_ID, and nothing happens for any other tab; a failure is said
// on stderr, never returned.
func collectMain(args []string, stdout, stderr io.Writer) error {
	var hook bool
	fs := flag.NewFlagSet("qm questions collect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&hook, "hook", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return fmt.Errorf("%w: qm questions collect takes only --hook", errUsage)
	}
	var p up.Project
	if hook {
		tab := os.Getenv("AGT_SESSION_ID")
		if tab == "" {
			return nil
		}
		projects, err := up.All()
		if err != nil {
			pageWarn(stderr, err)
			return nil
		}
		found := false
		for _, q := range projects {
			if coordinatorTab(q) == tab {
				p, found = q, true
				break
			}
		}
		if !found {
			return nil
		}
	} else {
		var err error
		if p, err = questionsProject(); err != nil {
			return err
		}
	}
	// Never failed by agterm: said on stderr. Only bad usage, or no
	// project, fails the command.
	if err := collect(p, stdout, stderr); err != nil {
		printErr(stderr, "qm questions collect", err)
	}
	return nil
}

// collectRounds bounds the reads of one collect (32 messages each).
const collectRounds = 8

// collect reads the mail of the mailbox p's page sends to and answers
// through the store, with via "page", every message that is a valid answer
// of p to an open question. A message is taken out of the mailbox once it
// is answered, or refused for good (not an answer, another project's, a
// question that is not open, a choice or a note that does not fit), and
// those refused are counted; one the store could not take (its lock, a
// write) stays for the next collect.
func collect(p up.Project, stdout, stderr io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), pageTimeout)
	defer cancel()
	taken, dropped, err := collectMail(ctx, p, stdout, stderr)
	if dropped > 0 {
		what := "messages that were not valid answers"
		if dropped == 1 {
			what = "message that was not a valid answer"
		}
		printLine(stderr, "qm questions collect: dropped %d %s", dropped, what)
	}
	if taken+dropped > 0 {
		// The page learns what was taken, and what was not.
		refreshPage(stderr, p, nil)
	}
	return err
}

// collectMail is collect's work on the mailbox, within ctx: how many
// answers it took and how many messages it dropped. It does not refresh
// the page.
func collectMail(ctx context.Context, p up.Project, stdout, stderr io.Writer) (taken, dropped int, err error) {
	tab := coordinatorTab(p)
	if tab == "" {
		return 0, 0, errors.New("the project's coordinator does not run in agterm: no page, no mail")
	}
	a := pageCtl()
	mailbox := recordedMailbox(p.ID)
	if !strings.HasPrefix(mailbox, tab+":") {
		path, err := pagePath(p.ID)
		if err != nil {
			return 0, 0, err
		}
		spot, err := a.PageSpot(ctx, tab, path)
		switch {
		case err != nil:
			return 0, 0, err
		case !spot.Found || len(spot.Panes) == 0:
			return 0, 0, errors.New("the coordinator's tab is not open in agterm")
		}
		mailbox = chooseMailbox(tab, spot, "")
	}
	var kept error
	// answered is one change taken, an answer or a set-aside, logged in
	// the mailbox's order.
	type answered struct {
		q       questions.Question
		choice  int
		note    string
		discuss bool
	}
	var log []answered
	// unread says why a reading that failed at nothing still left mail
	// unread: the mailbox is then not recorded as read.
	var unread string
	for round := 1; ; round++ {
		mail, err := a.ReadMail(ctx, mailbox)
		if err != nil {
			kept = err
			break
		}
		var done []string
		for _, m := range mail {
			if !qpage.IsAnswer(m.Body) {
				continue // not the page's: another program's mail stays
			}
			msg, err := qpage.ParseMessage(m.Body)
			if err == nil && msg.Project != p.ID {
				err = errors.New("another project's answer")
			}
			if err != nil {
				dropped++
				done = append(done, m.ID)
				continue
			}
			var q questions.Question
			set := true
			if msg.Kind == qpage.DiscussKind {
				// The page offers D only on a question not in discussion: one
				// already in discussion is this message delivered again, and
				// its record (a newer note) stays.
				q, set, err = questions.DiscussOnce(ctx, p.ID, msg.Question, msg.Note, "page", time.Now())
			} else {
				q, err = questions.AnswerQuestionCtx(ctx, p.ID, msg.Question, msg.Choice, msg.Note, "page", time.Now())
			}
			switch {
			case err == nil && msg.Kind == qpage.DiscussKind:
				done = append(done, m.ID)
				if set {
					taken++
					log = append(log, answered{q: q, discuss: true})
					printDiscuss(stdout, q)
				}
			case err == nil:
				taken++
				done = append(done, m.ID)
				log = append(log, answered{q: q, choice: msg.Choice, note: msg.Note})
				printAnswer(stdout, q, msg.Choice, msg.Note)
			case questions.Definite(err):
				dropped++
				done = append(done, m.ID)
			default:
				kept = fmt.Errorf("an answer was left in the mailbox for the next collect: %w", err)
			}
		}
		if err := a.AckMail(ctx, mailbox, done); err != nil {
			// Taken again next time: the store refuses a second answer.
			kept = err
			break
		}
		// Up to 32 messages are read at a time, the oldest first.
		if kept != nil || len(mail) < 32 {
			break
		}
		if len(done) == 0 {
			// A batch of other mail with none of the page's: the page's
			// messages behind it cannot be read.
			unread = "32 or more messages of other mail are ahead in the coordinator pane's mailbox; the page's messages behind them wait until those are read"
			break
		}
		if round == collectRounds {
			unread = "more mail is left in the coordinator pane's mailbox for the next collect"
			break
		}
	}
	switch {
	case unread != "":
		printLine(stderr, "qm questions collect: %s", unread)
	case kept == nil:
		if err := recordCollected(p.ID, time.Now()); err != nil {
			kept = err
		}
	}
	// The decision log has a lock of its own: its records are written
	// within ctx, or said not written.
	logged := make(chan struct{})
	var logErr bytes.Buffer
	go func() {
		defer close(logged)
		for _, l := range log {
			if l.discuss {
				logQuestion(&logErr, p, "discussed", l.q.ID, map[string]any{"note": l.q.Discussion.Note != "", "via": "page"})
			} else {
				logAnswer(&logErr, p, l.q, l.choice, l.note, "page")
			}
		}
	}()
	select {
	case <-logged:
		_, _ = stderr.Write(logErr.Bytes())
	case <-ctx.Done():
		if len(log) > 0 {
			printErr(stderr, "qm questions collect", errors.New("the decision log was not written in time"))
		}
	}
	return taken, dropped, kept
}
