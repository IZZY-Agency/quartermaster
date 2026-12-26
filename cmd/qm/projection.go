package main

// Under agterm qm keeps one sidebar projection per project: a named list of
// the coordinator's tab and the unfinished workers' tabs, in the window that
// holds the coordinator. A list under qm's name for the project is qm's: qm
// sets and deletes it whoever set it, and keeps no record of it. Keeping it
// changes nothing on screen unless the sidebar shows it already; qm focus
// shows it.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/up"
	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// projectionTimeout bounds one pass over a project's list (reading the
// windows and the set or delete), and each step of qm focus: as long as the
// tints of one check of qm watch. A variable for the tests.
var projectionTimeout = 3 * time.Second

// projectionNameLimit is agterm's longest projection name, in characters.
const projectionNameLimit = 64

// errUnlisted: agterm's windows could not be listed. qm watch says nothing of
// it, as an agterm that does not run has no list to keep.
var errUnlisted = errors.New("agterm's windows were not listed")

// projectionName is the name of project p's list: "qm: " and the name qm
// gives the project, cut to agterm's limit.
func projectionName(p up.Project) string {
	project := p.Workspace
	if project == "" {
		project = p.ID
	}
	name := []rune("qm: " + project)
	return string(name[:min(len(name), projectionNameLimit)])
}

// listNote keeps project id's list and returns the note to print when that
// failed: a list is never in the way of what a command does.
func listNote(id string) []string {
	if _, err := listProject(context.Background(), pageCtl(), id); err != nil {
		return []string{"sidebar list not updated: " + err.Error()}
	}
	return nil
}

// listProject makes agterm's list of project id what it should be now, and
// returns the window it is in ("" for none): the coordinator's tab and the
// tabs of the workers not marked done, those of them open in the
// coordinator's window (agterm refuses a set with any other id). The list of
// that name in another window is deleted, and every one after qm down and once
// the coordinator's tab is gone. With up.projection off, or a coordinator not
// recorded in agterm, agterm is asked nothing.
func listProject(ctx context.Context, ctl launch.Agterm, id string) (string, error) {
	cfg, err := config.Load()
	if err != nil || !cfg.UpProjection() {
		return "", err
	}
	p, found, err := up.LoadID(id)
	if err != nil || !found {
		return "", err
	}
	recs, err := declog.Read(time.Time{})
	if err != nil {
		return "", err
	}
	tabs := up.RecordedTabs(p, recs)
	coord := tabs[p.Coordinator.ID]
	if coord.Launcher != "agterm" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, projectionTimeout)
	defer cancel()
	windows, werr := ctl.Windows(ctx)
	if werr != nil && !errors.Is(werr, launch.ErrPartial) {
		return "", fmt.Errorf("%w: %w", errUnlisted, werr)
	}
	home := -1
	if p.DownAt.IsZero() {
		home = holding(windows, coord.ID)
		if home < 0 && werr != nil {
			return "", fmt.Errorf("%w: %w", errUnlisted, werr) // the coordinator may be in the one not read
		}
	}
	name := projectionName(p)
	for i, w := range windows {
		if _, ok := w.Projections[name]; ok && i != home {
			if err := ctl.DeleteProjection(ctx, w.ID, name); err != nil {
				return "", err
			}
		}
	}
	if home < 0 {
		return "", nil
	}
	handoff, err := up.HandoffDir()
	if err != nil {
		return "", err
	}
	workers, err := watch.Workers(p, recs, handoff)
	if err != nil {
		return "", err
	}
	want := []string{coord.ID}
	for _, c := range workers {
		ref := tabs[c.SessionID]
		if ref.Launcher == "agterm" && slices.Contains(windows[home].Sessions, ref.ID) && !slices.Contains(want, ref.ID) {
			want = append(want, ref.ID)
		}
	}
	window := windows[home].ID
	// Not set when it holds these already, so a check of qm watch with nothing
	// new only reads.
	if have, ok := windows[home].Projections[name]; ok && sameMembers(have, want) {
		return window, nil
	}
	if err := ctl.SetProjection(ctx, window, name, want); err != nil {
		return "", err
	}
	return window, nil
}

// sameMembers says whether a and b hold the same ids, in any order: agterm
// lists a projection's members in tree order.
func sameMembers(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
