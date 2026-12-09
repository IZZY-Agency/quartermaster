package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// An attended worker files its questions to the owner on the list, as the
// coordinator does, and waits for their answers itself (#186): qm questions
// wait, run in the background, ends with the first answer or set-aside of
// its questions, told once, and its end wakes the worker. Nothing types into
// a pane and no session relays. A quiet worker asks the coordinator by
// message: the coordinator decides what it can and files the rest, which
// keeps the list short.

// errQuietAsker refuses qm ask in a session that is not the coordinator or
// an attended worker.
var errQuietAsker = errors.New("only the coordinator and a worker the owner asked for (attended) file questions: ask the coordinator by message (SendMessage); it decides what it can and files the rest")

// askerHere is who files a question from this session: "" for the
// coordinator (no QM_ROLE), the session's name for an attended worker, and
// errQuietAsker for any other session qm started (a quiet worker, a
// reviewer).
func askerHere() (string, error) {
	switch os.Getenv("QM_ROLE") {
	case "":
		return "", nil
	case "worker":
		name := os.Getenv("QM_SESSION_NAME")
		if os.Getenv(spawn.AttendedEnv) == "1" && questions.ValidAsker(name) {
			return name, nil
		}
	}
	return "", errQuietAsker
}

// ownersOnly refuses cmd, the owner's (an answer, a set-aside), in any
// session qm started: a worker or a reviewer never answers for the owner.
func ownersOnly(cmd string) error {
	if os.Getenv("QM_ROLE") != "" {
		return fmt.Errorf("%s is the owner's: a session qm started does not answer for the owner", cmd)
	}
	return nil
}

// askersOnly refuses a change that is the asker's (settle, withdraw) of
// question id to anyone else: the coordinator may make it on any question,
// an attended worker on its own only, any other session qm started on none.
func askersOnly(project, id string) error {
	asker, err := askerHere()
	if err != nil {
		return err
	}
	if asker == "" {
		return nil
	}
	q, err := questions.Load(project, id)
	if err != nil {
		return err
	}
	if q.Asker != asker {
		who := "the coordinator"
		if !q.ByCoordinator() {
			who = q.Asker
		}
		return fmt.Errorf("question %s is not yours: %s asked it", q.ID, who)
	}
	return nil
}

// waitLook is how often qm questions wait looks at the list.
var waitLook = 2 * time.Second

// waitMain runs qm questions wait.
func waitMain(args []string, stdout, stderr io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("%w: qm questions wait takes no arguments", errUsage)
	}
	name, err := askerHere()
	if err != nil || name == "" {
		return errors.New("qm questions wait is an attended worker's: it waits for the questions that worker filed (the coordinator's qm watch waits for its own)")
	}
	p, err := questionsProject()
	if err != nil {
		return err
	}
	release, err := questions.HoldWaiter(p.ID, name)
	if errors.Is(err, questions.ErrWaiterRuns) {
		printLine(stdout, "qm questions wait: one already runs for this worker; its end wakes you")
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	session := findSession()
	if session == 0 {
		printLine(stderr, "qm questions wait: no Claude Code session found: an orphaned wait would not notice its session end")
	}
	for {
		if session > 0 && sessionGone(session) {
			// An orphan (the session crashed or its tab closed): it tells no
			// one, and the coordinator's watch takes the questions over.
			printLine(stdout, "qm questions wait: the worker's session ended; the coordinator's watch takes its questions over")
			return nil
		}
		collectForWait(p)
		qs, bad := questions.List(p.ID)
		told, waiting := tellAsker(ctx, stdout, stderr, p.ID, name, qs)
		if told > 0 {
			return nil
		}
		if waiting == 0 {
			if len(bad) > 0 {
				// A question of this worker's may be among the unread.
				printErr(stderr, "qm questions wait", errors.Join(bad...))
			}
			printLine(stdout, "qm questions wait: no open question of yours")
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(waitLook):
		}
	}
}

// findSession is the process id of the Claude Code session this wait runs
// under: CLAUDE_PID, which Claude Code gives its tools' shells, else the
// nearest ancestor named claude; 0 when there is none, as in a terminal.
// Tests replace it.
var findSession = func() int {
	if pid, err := strconv.Atoi(os.Getenv("CLAUDE_PID")); err == nil && pid > 1 {
		return pid
	}
	pid := os.Getppid()
	for range 8 {
		if pid <= 1 {
			return 0
		}
		out, err := exec.Command("ps", "-o", "ppid=,comm=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return 0
		}
		f := strings.Fields(string(out))
		if len(f) < 2 {
			return 0
		}
		if filepath.Base(strings.Join(f[1:], " ")) == "claude" {
			return pid
		}
		if pid, err = strconv.Atoi(f[0]); err != nil {
			return 0
		}
	}
	return 0
}

// sessionGone says whether process pid has ended; tests replace it.
var sessionGone = func(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err != nil && !errors.Is(err, syscall.EPERM)
}

// collectForWait takes the answers the agterm page left in the
// coordinator pane's mailbox, as the watch does at each look, best effort
// and silent: the page sends every answer there, whoever asked.
func collectForWait(p up.Project) {
	if coordinatorTab(p) == "" || recordedMailbox(p.ID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), watchCollectBound)
	defer cancel()
	if taken, dropped, _ := collectMail(ctx, p, io.Discard, io.Discard); taken+dropped > 0 {
		if syncRow(ctx, p, nil) != nil {
			spawnRows()
		}
	}
}

// tellAsker prints each answer and set-aside of asker's questions among qs
// that no one told yet, claimed once for the waiter (one the coordinator's
// watch claimed is the coordinator's now; a ruling recorded with qm
// questions settle is the worker's own: never told back). waiting is how
// many of its questions it still waits for: open and not set aside.
func tellAsker(ctx context.Context, stdout, stderr io.Writer, project, asker string, all []questions.Question) (told, waiting int) {
	qs := slices.Clone(all)
	slices.SortFunc(qs, func(a, b questions.Question) int { return strings.Compare(a.ID, b.ID) })
	marks, err := questions.Told(project)
	if err != nil {
		printErr(stderr, "qm questions wait", err)
		marks = questions.ToldMarks{}
	}
	for _, q := range qs {
		if q.Asker != asker {
			continue
		}
		var key, text string
		var stamp int64
		switch {
		case q.State == questions.StateAnswered && q.Answer != nil && q.Answer.Via != questions.ViaConversation:
			key, stamp, text = questions.AnswerKey(q.ID), q.AnsweredAt.UnixNano(), watch.AnswerText(q)
		case q.InDiscussion():
			key, stamp, text = questions.DiscussionKey(q.ID), q.Discussion.Since.UnixNano(), watch.DiscussText(q)
		case q.Waiting():
			waiting++
			continue
		default:
			continue
		}
		if _, done := marks.Get(key, stamp); done {
			continue // told already, to this worker or to the coordinator
		}
		// A lost claim is another teller's (a watch that took it over).
		claimed, _, kept, err := questions.ClaimToldReport(ctx, project, key, stamp, questions.ByWaiter)
		toldResetNote(stderr, "qm questions wait", kept)
		if err != nil {
			// Better twice than never: told now, and maybe again.
			printErr(stderr, "qm questions wait", err)
			claimed = true
		}
		if claimed {
			told++
			_, _ = io.WriteString(stdout, text)
		}
	}
	return told, waiting
}

// toldResetNote says, once per reset (kept is the damaged file a claim set
// aside, "" when it did not), that the told marks started again: what the
// reset costs is an answer given before it and not yet told.
func toldResetNote(stderr io.Writer, of, kept string) {
	if kept == "" {
		return
	}
	printLine(stderr, "%s: the told marks were damaged and started again; the damaged file is kept at %s; an answer given before now and not yet told will not be told: check `qm questions --all`", of, kept)
}
