package up

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

// state062 is a project file as qm 0.6.2 saved it under agterm: the project's
// workspace by name, its tabs by id (hand-written).
const state062 = `{
  "version": 1,
  "id": "shop-dbea7844",
  "root": "/work/shop",
  "workspace": "clients",
  "launcher": "agterm",
  "claude_args": [],
  "coordinator": {"session_id": "c1", "name": "clients-coord", "started": "2026-12-01T09:00:00Z", "adopted": true},
  "sessions": {
    "c1": {"launcher": "agterm", "id": "t-c", "name": "clients-coord", "adopted": true},
    "w1": {"launcher": "agterm", "id": "t-w1", "name": "clients-w1"}
  },
  "created": "2026-12-01T09:00:00Z"
}
`

// A state 0.6.2 saved loads and works with no step by the user: its tabs are
// found by id though they were dragged to other workspaces and windows, and
// qm down closes them; the saved workspace stays, a label.
func TestState062LoadsAndItsTabsAreFoundAnywhere(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	path := mustPath(t, "shop-dbea7844")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(state062), 0o600); err != nil {
		t.Fatal(err)
	}
	p, ok, err := LoadID("shop-dbea7844")
	if err != nil || !ok {
		t.Fatalf("not loaded: %v", err)
	}
	if p.Workspace != "clients" || p.Coordinator.ID != "c1" || !p.Coordinator.Adopted || p.Sessions["w1"].ID != "t-w1" {
		t.Fatalf("loaded %+v", p)
	}
	// The coordinator's tab is in a workspace of its own name, the worker's in
	// a second window: neither is in "clients".
	f := &fakeAgterm{ws: "mine", tree: []launch.SessionRef{{ID: "t-c", Name: "clients-coord"}}, other: []launch.SessionRef{{ID: "t-w1", Name: "clients-w1"}}, idle: map[string]bool{"t-c": true, "t-w1": true}}
	a := launch.Agterm{Bin: "agtermctl", Run: f.run}
	// The plan's steps name the loaded coordinator.
	steps := []Step{
		{Candidate: Candidate{Role: RoleWorker, SessionID: "w1", Name: "clients-w1", Cwd: "/work/shop"}, Action: Resume},
		{Candidate: Candidate{Role: RoleCoordinator, SessionID: p.Coordinator.ID, Name: p.Coordinator.Name, Cwd: "/work/shop"}, Action: Resume},
	}
	for _, o := range Down(context.Background(), &p, steps, agtermTerms{a}, false) {
		if o.Err != nil {
			t.Errorf("%s: %v", o.Step.Name, o.Err)
		}
	}
	var closed []string
	for _, c := range f.calls {
		if len(c) > 1 && c[0] == "session" && c[1] == "close" {
			closed = append(closed, c[slices.Index(c, "--target")+1])
		}
	}
	if !slices.Equal(closed, []string{"t-w1", "t-c"}) {
		t.Errorf("closed %v, want the worker's tab then the coordinator's", closed)
	}
	saved, err := readProject(path)
	if err != nil || saved.Workspace != "clients" || len(saved.Sessions) != 0 {
		t.Errorf("saved %+v, %v: want the label kept and the closed tabs dropped", saved, err)
	}
}
