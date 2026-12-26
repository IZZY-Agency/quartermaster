package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// adoptedInto saves m's project as 0.6.2 adopted it into a workspace
// named ws, which is not its folder's name.
func adoptedInto(t *testing.T, m *upMachine, ws string) up.Project {
	t.Helper()
	p := m.project(t)
	p.Workspace = ws
	if err := up.Save(p); err != nil {
		t.Fatal(err)
	}
	return p
}

// qm up renames, once, an agterm project's foreign label to its folder's
// name, and says so in one line.
func TestUpRenamesAForeignLabelOnce(t *testing.T) {
	m := newUpMachine(t)
	p := adoptedInto(t, m, "clients")
	code, out, errs := runQM("up", "--yes")
	want := "project " + p.ID + ": the workers' names now start with proj, the project folder's name, not clients; a worker named before is still found by either name\n"
	if code != 0 || !strings.HasPrefix(out, want) {
		t.Fatalf("exit %d, stderr %q, stdout:\n%s", code, errs, out)
	}
	t.Logf("printed: %s", strings.TrimSuffix(want, "\n"))
	got := loadProject(t, m.root)
	if got.Workspace != "proj" || !slices.Equal(got.FormerWorkspaces, []string{"clients"}) {
		t.Errorf("saved label %q, former %v", got.Workspace, got.FormerWorkspaces)
	}
	if _, out, _ := runQM("up", "--yes"); strings.Contains(out, "now start with") {
		t.Errorf("renamed again:\n%s", out)
	}
}

// A dry run renames nothing.
func TestUpDryRunRenamesNothing(t *testing.T) {
	m := newUpMachine(t)
	adoptedInto(t, m, "clients")
	if code, out, errs := runQM("up", "--dry-run"); code != 0 || strings.Contains(out, "now start with") {
		t.Fatalf("exit %d, stderr %q, stdout:\n%s", code, errs, out)
	}
	if got := loadProject(t, m.root); got.Workspace != "clients" || got.FormerWorkspaces != nil {
		t.Errorf("dry run saved label %q, former %v", got.Workspace, got.FormerWorkspaces)
	}
}

// A run that starts its sessions in tmux renames nothing: there the
// workspace is the tmux session.
func TestUpUnderTmuxRenamesNothing(t *testing.T) {
	m := newUpMachine(t)
	adoptedInto(t, m, "clients")
	swap(t, &upPick, func(string) (launch.Launcher, error) {
		return launch.Tmux{Bin: "tmux", Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if args[0] == "-u" {
				args = args[1:]
			}
			switch args[0] {
			case "has-session":
				return nil, errors.New("can't find session: proj")
			case "list-windows":
				return nil, errors.New("can't find session: clients")
			}
			return []byte("@7\n"), nil
		}}, nil
	})
	var out, errb bytes.Buffer
	if code := run([]string{"up", "--yes"}, &out, &errb); code != 0 || strings.Contains(out.String(), "now start with") {
		t.Fatalf("exit %d, stderr %q, stdout:\n%s", code, errb.String(), out.String())
	}
	if got := loadProject(t, m.root); got.Workspace != "clients" {
		t.Errorf("label %q under tmux", got.Workspace)
	}
}

// A worker named under the former label is found by its full name and by its
// bare one once the label is renamed.
func TestUpDoneFindsAWorkerNamedBeforeTheRename(t *testing.T) {
	for _, arg := range []string{"w1", "clients-w1"} {
		t.Run(arg, func(t *testing.T) {
			m := newUpMachine(t)
			p := adoptedInto(t, m, "clients")
			m.worker(t, p, "clients-w1")
			if _, err := up.RenameLabel(&p, nil); err != nil || p.Workspace != "proj" {
				t.Fatalf("rename: %v, label %q", err, p.Workspace)
			}
			var out, errb bytes.Buffer
			if code := run([]string{"up", "done", arg}, &out, &errb); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errb.String())
			}
			if _, ok := loadProject(t, m.root).Done[upWorkerID]; !ok {
				t.Errorf("clients-w1 not marked done")
			}
		})
	}
}

// A run refused for its options renames nothing.
func TestUpRefusedRunRenamesNothing(t *testing.T) {
	m := newUpMachine(t)
	adoptedInto(t, m, "clients")
	if code, out, _ := runQM("up", "--new", "--yes"); code == 0 || strings.Contains(out, "now start with") {
		t.Fatalf("exit %d, stdout:\n%s", code, out)
	}
	if got := loadProject(t, m.root); got.Workspace != "clients" {
		t.Errorf("label %q after a refused run", got.Workspace)
	}
}
