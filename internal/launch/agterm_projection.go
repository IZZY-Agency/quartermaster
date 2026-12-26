package launch

// agterm's sidebar projections (agterm 0.49): a named set of one window's
// sessions that its sidebar can show in place of the workspace tree. A
// projection lives in memory, per window, until the window closes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
)

// ErrNoProjections: the agterm on this machine does not know sidebar
// projections.
var ErrNoProjections = errors.New("this agterm has no sidebar projections; update agterm to 0.49 or later")

// Window is one open agterm window: the ids of the sessions it holds, and its
// projections by name with the members agterm lists for each.
type Window struct {
	ID          string
	Sessions    []string
	Projections map[string][]string
}

// Windows reads every open window. A window that was not read is left out and
// the error matches ErrPartial; a window list that was not read is a plain
// error, since a projection is set in a window named by its id.
func (a Agterm) Windows(ctx context.Context) ([]Window, error) {
	ids, _, err := a.openWindows(ctx)
	if err != nil {
		return nil, fmt.Errorf("agterm: %w", err)
	}
	var (
		out      []Window
		firstErr error
	)
	for _, id := range ids {
		w, err := a.window(ctx, id)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("window %s was not read: %w", id, err)
			}
			continue
		}
		out = append(out, w)
	}
	if firstErr != nil {
		return out, fmt.Errorf("agterm: %w: %v", ErrPartial, firstErr)
	}
	return out, nil
}

// window reads one window's tree: agtermctl tree --json --window ID.
func (a Agterm) window(ctx context.Context, id string) (Window, error) {
	raw, err := a.call(ctx, "tree", "tree", "--json", "--window", id)
	if err != nil {
		return Window{}, err
	}
	var res struct {
		Tree struct {
			Workspaces []struct {
				Sessions []struct {
					ID string `json:"id"`
				} `json:"sessions"`
			} `json:"workspaces"`
			Projections []struct {
				Name     string   `json:"name"`
				Sessions []string `json:"sessions"`
			} `json:"projections"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return Window{}, fmt.Errorf("%s tree: unexpected result: %w", a.Bin, err)
	}
	w := Window{ID: id}
	for _, ws := range res.Tree.Workspaces {
		for _, s := range ws.Sessions {
			w.Sessions = append(w.Sessions, s.ID)
		}
	}
	for _, p := range res.Tree.Projections {
		if w.Projections == nil {
			w.Projections = map[string][]string{}
		}
		w.Projections[p.Name] = p.Sessions
	}
	return w, nil
}

// SetProjection stores sessions, all of window, as projection name, replacing
// its members. It shows nothing: a sidebar that shows the projection already
// updates in place. agterm refuses the whole call when one id is not a session
// of the window.
func (a Agterm) SetProjection(ctx context.Context, window, name string, sessions []string) error {
	return a.projection(ctx, "set", window, name, sessions...)
}

// ShowProjection makes window's sidebar show projection name.
func (a Agterm) ShowProjection(ctx context.Context, window, name string) error {
	return a.projection(ctx, "show", window, name)
}

// DeleteProjection forgets window's projection name; a sidebar that shows it
// returns to the workspace tree.
func (a Agterm) DeleteProjection(ctx context.Context, window, name string) error {
	return a.projection(ctx, "delete", window, name)
}

// projection runs: agtermctl sidebar projection VERB --window W --json --
// NAME [ID...]. The name follows "--", so one that starts with a dash is not
// read as an option.
func (a Agterm) projection(ctx context.Context, verb, window, name string, sessions ...string) error {
	args := []string{"sidebar", "projection", verb, "--window", window, "--json"}
	// call adds no --socket to arguments with "--".
	if a.Socket != "" {
		args = append(args, "--socket", a.Socket)
	}
	args = append(append(args, "--", name), sessions...)
	if _, err := a.call(ctx, "sidebar projection "+verb, args...); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == usageExit {
			return ErrNoProjections
		}
		return fmt.Errorf("agterm: %w", err)
	}
	return nil
}

// ShowTree returns window's sidebar to the workspace tree.
func (a Agterm) ShowTree(ctx context.Context, window string) error {
	if _, err := a.call(ctx, "sidebar mode", "sidebar", "mode", "tree", "--window", window, "--json"); err != nil {
		return fmt.Errorf("agterm: %w", err)
	}
	return nil
}
