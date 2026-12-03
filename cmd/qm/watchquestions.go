package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// listQuestions reads a project's questions; tests replace it.
var listQuestions = questions.List

// watchQuestionsBound is how long one look of qm watch waits for the question
// folder: past it the look goes on without a new reading.
var watchQuestionsBound = 2 * time.Second

// watchCollectBound is how long a reading first spends taking the answers
// the agterm page left in the coordinator's mailbox (qm questions collect),
// inside watchQuestionsBound, so a page answer ends the watch without
// agterm's message hook.
var watchCollectBound = 1500 * time.Millisecond

// questionReader reads the questions of project for qm watch, one reading at a
// time: a reading that hangs is waited for up to watchQuestionsBound once, and
// later looks only take its result when it comes, so a slow folder neither
// stalls the watch nor piles up readings.
type questionReader struct {
	project string
	// up is the project, when its coordinator runs in agterm: each reading
	// then collects the page's answers first, best effort and silent.
	up      *up.Project
	pending chan questionReply
}

type questionReply struct {
	qs  []questions.Question
	err error
}

// read is the project's questions; with an error, the questions read are those
// of the good files (nil when the folder was not read at all).
func (r *questionReader) read(ctx context.Context) ([]questions.Question, error) {
	slow := fmt.Errorf("%w: not read within %v", watch.ErrQuestionsPending, watchQuestionsBound)
	if r.pending != nil {
		// The last look's reading still runs: take it if it is done, never wait.
		select {
		case rep := <-r.pending:
			r.pending = nil
			return rep.qs, rep.err
		default:
			return nil, slow
		}
	}
	ch := make(chan questionReply, 1)
	r.pending = ch
	project, proj := r.project, r.up
	go func() {
		// Only where qm made a page: without one there is no mail to take.
		if proj != nil && coordinatorTab(*proj) != "" && recordedMailbox(proj.ID) != "" {
			// Within one bound: the mail, then the row (the watch may end on
			// this very answer, and qm with it).
			cctx, cancel := context.WithTimeout(context.Background(), watchCollectBound)
			if taken, dropped, _ := collectMail(cctx, *proj, io.Discard, io.Discard); taken+dropped > 0 {
				if syncRow(cctx, *proj, nil) != nil {
					// Out of time here: a qm of its own keeps the row, as the
					// watch may end on this very answer.
					spawnRows()
				}
			}
			cancel()
		}
		qs, bad := listQuestions(project)
		ch <- questionReply{qs, errors.Join(bad...)}
	}()
	t := time.NewTimer(watchQuestionsBound)
	defer t.Stop()
	select {
	case rep := <-ch:
		r.pending = nil
		return rep.qs, rep.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.C:
		return nil, slow
	}
}

// spawnRows starts qm questions rows on its own, not waited for, so the
// rows are kept after this qm ends; tests replace it.
var spawnRows = func() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "questions", "rows")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// answerMarksPath is where qm watch keeps the answers it reported, beside the
// marks of the workers' events: a watch of an older qm rewrites those without
// the answers' field.
func answerMarksPath(id string) string {
	p := marksPath(id)
	if p == "" {
		return ""
	}
	return strings.TrimSuffix(p, ".json") + ".answers.json"
}
