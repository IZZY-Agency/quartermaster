package up

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

func saveProject(t *testing.T, root, workspace, launcher string) Project {
	t.Helper()
	p := Project{ID: ProjectID(root), Root: root, Workspace: workspace, Launcher: launcher}
	if err := Save(p); err != nil {
		t.Fatal(err)
	}
	return p
}

// worker.name_prefix auto is the project's saved label, under agterm as under
// tmux: stable, and unchanged for a project until its next qm up.
func TestAutoPrefixIsTheSavedLabel(t *testing.T) {
	projectState(t)
	root := namedDir(t, "shop")
	cfg := config.Defaults()
	for _, launcher := range []string{"agterm", "tmux"} {
		p := saveProject(t, root, "clients", launcher)
		if got := AutoPrefix(p); got != "clients" {
			t.Errorf("%s: AutoPrefix = %q, want the label clients", launcher, got)
		}
		if got, _, err := PrefixName(cfg, root, "", "", "db"); err != nil || got != "clients-db" {
			t.Errorf("%s, untied: %q, %v; want clients-db", launcher, got, err)
		}
	}
	// A configured prefix wins as today.
	saveProject(t, root, "clients", "agterm")
	cfg.ProjectNamePrefix[root] = "ut"
	if got, _, err := PrefixName(cfg, root, "", "", "db"); err != nil || got != "ut-db" {
		t.Errorf("configured: %q, %v; want ut-db", got, err)
	}
}

// A project adopted by 0.6.2 into a workspace of another name is renamed
// once, at its next qm up, to its folder's plain name when that is free; the
// former label is kept.
func TestRenameLabelToThePlainFolderName(t *testing.T) {
	projectState(t)
	root := namedDir(t, "shop")
	p := saveProject(t, root, "clients", "agterm")
	before := AutoPrefix(p)
	former, err := RenameLabel(&p, nil)
	if err != nil || former != "clients" || p.Workspace != "shop" || !slices.Equal(p.FormerWorkspaces, []string{"clients"}) {
		t.Fatalf("RenameLabel = %q, %v; project %+v", former, err, p)
	}
	if before != "clients" || AutoPrefix(p) != "shop" {
		t.Errorf("prefix before %q, after %q; want clients, then shop", before, AutoPrefix(p))
	}
	saved, _, err := Load(root)
	if err != nil || saved.Workspace != "shop" || !slices.Equal(saved.FormerWorkspaces, []string{"clients"}) {
		t.Errorf("saved %+v, %v", saved, err)
	}
	// Once: the next qm up keeps it, even with another project named shop
	// saved since.
	saveProject(t, namedDir(t, "shop"), "shop", "agterm")
	if former, err := RenameLabel(&saved, nil); err != nil || former != "" || saved.Workspace != "shop" || len(saved.FormerWorkspaces) != 1 {
		t.Errorf("renamed again: %q, %v, %+v", former, err, saved)
	}
}

// When another saved project has the folder's name, the label is the hashed
// form WorkspaceName gives, never a name another project has.
func TestRenameLabelToTheHashedNameWhenTaken(t *testing.T) {
	projectState(t)
	other := saveProject(t, namedDir(t, "shop"), "shop", "agterm")
	root := namedDir(t, "shop")
	p := saveProject(t, root, "clients", "agterm")
	if _, err := RenameLabel(&p, nil); err != nil {
		t.Fatal(err)
	}
	want := WorkspaceName(root, func(n string) bool { return n == other.Workspace })
	if p.Workspace != want || p.Workspace == "shop" {
		t.Errorf("label %q, want %q", p.Workspace, want)
	}
	// A second project, adopted into the same workspace, gets yet another
	// label: never one a saved project has.
	root2 := namedDir(t, "shop")
	q := saveProject(t, root2, "clients", "agterm")
	if _, err := RenameLabel(&q, nil); err != nil {
		t.Fatal(err)
	}
	if q.Workspace == "shop" || q.Workspace == p.Workspace {
		t.Errorf("label %q is another project's", q.Workspace)
	}
}

// A tmux project is never renamed: there the workspace is the tmux session.
// Nor is an agterm project already named after its folder.
func TestRenameLabelLeavesTmuxAndOwnNames(t *testing.T) {
	projectState(t)
	tm := saveProject(t, namedDir(t, "shop"), "sess", "tmux")
	if former, err := RenameLabel(&tm, nil); err != nil || former != "" || tm.Workspace != "sess" || tm.FormerWorkspaces != nil {
		t.Errorf("tmux renamed: %q, %v, %+v", former, err, tm)
	}
	root := namedDir(t, "app")
	for _, own := range []string{"app", WorkspaceName(root, func(string) bool { return true })} {
		p := saveProject(t, root, own, "agterm")
		if former, err := RenameLabel(&p, nil); err != nil || former != "" || p.Workspace != own {
			t.Errorf("own name %q renamed: %q, %v, %+v", own, former, err, p)
		}
	}
}

// A worker named under the former label is still found, by its full name and
// by its bare one.
func TestPrefixesHoldTheFormerLabels(t *testing.T) {
	projectState(t)
	root := namedDir(t, "shop")
	p := saveProject(t, root, "clients", "agterm")
	if _, err := RenameLabel(&p, nil); err != nil {
		t.Fatal(err)
	}
	got := Prefixes(config.Defaults(), p)
	if !slices.Equal(got, []string{"shop", "clients"}) {
		t.Errorf("Prefixes = %v, want shop and clients", got)
	}
	workers := []NamedWorker{{Name: "clients-db"}, {Name: "shop-api"}}
	for in, want := range map[string]string{"db": "clients-db", "clients-db": "clients-db", "api": "shop-api"} {
		full, ok, err := ResolveName(workers, in, got)
		if err != nil || !ok || full != want {
			t.Errorf("%s: %q, %v, %v; want %s", in, full, ok, err, want)
		}
	}
	// Under tmux: the workspace alone, as today.
	if got := Prefixes(config.Defaults(), Project{Root: root, Workspace: "sess", Launcher: "tmux"}); !slices.Equal(got, []string{"sess"}) {
		t.Errorf("tmux Prefixes = %v", got)
	}
}

// The state an older qm reads: workspace holds the new label, and the former
// labels are written only when there are some.
func TestRenamedStateForAnOlderReader(t *testing.T) {
	projectState(t)
	root := namedDir(t, "shop")
	p := saveProject(t, root, "clients", "agterm")
	raw, err := os.ReadFile(mustPath(t, p.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "former_workspaces") {
		t.Errorf("an empty list written:\n%s", raw)
	}
	if _, err := RenameLabel(&p, nil); err != nil {
		t.Fatal(err)
	}
	if raw, err = os.ReadFile(mustPath(t, p.ID)); err != nil {
		t.Fatal(err)
	}
	var old struct {
		Workspace string `json:"workspace"`
	}
	if err := json.Unmarshal(raw, &old); err != nil || old.Workspace != "shop" {
		t.Errorf("an older reader sees workspace %q, %v:\n%s", old.Workspace, err, raw)
	}
	if !strings.Contains(string(raw), `"former_workspaces": [`) {
		t.Errorf("former labels not written:\n%s", raw)
	}
}

// A label with a longer hash of the folder's root (WorkspaceName falls back
// to one when the shorter form is taken too) is the project's own: it is
// never renamed, whatever length WorkspaceName picks.
func TestRenameLabelLeavesAnyHashLength(t *testing.T) {
	projectState(t)
	root := namedDir(t, "app")
	h := rootHash(root)
	for _, n := range []int{4, 8, 16, len(h)} {
		own := "app-" + h[:n]
		p := saveProject(t, root, own, "agterm")
		if former, err := RenameLabel(&p, nil); err != nil || former != "" || p.Workspace != own {
			t.Errorf("%d-character hash %q renamed: %q, %v, %+v", n, own, former, err, p)
		}
	}
	// Another root's hash is not this project's.
	other := "app-" + rootHash(namedDir(t, "app"))[:8]
	p := saveProject(t, root, other, "agterm")
	if former, err := RenameLabel(&p, nil); err != nil || former != other {
		t.Errorf("another root's hash kept: %q, %v, %+v", former, err, p)
	}
}

// When other projects have the folder's name and its short hashed form too,
// the label never becomes a name another project has.
func TestRenameLabelNeverTakesAnOccupiedName(t *testing.T) {
	projectState(t)
	root := namedDir(t, "shop")
	short := WorkspaceName(root, func(string) bool { return true })[:len("shop-")+4]
	saveProject(t, namedDir(t, "shop"), "shop", "agterm")
	saveProject(t, namedDir(t, "other"), short, "agterm")
	p := saveProject(t, root, "clients", "agterm")
	if _, err := RenameLabel(&p, nil); err != nil {
		t.Fatal(err)
	}
	if p.Workspace == "shop" || p.Workspace == short {
		t.Errorf("label %q is another project's", p.Workspace)
	}
}

// A project that still has tmux windows recorded keeps its label: under tmux
// it names the tmux session they are in.
func TestRenameLabelWaitsForTmuxWindows(t *testing.T) {
	projectState(t)
	root := namedDir(t, "shop")
	p := saveProject(t, root, "clients", "agterm")
	held := map[string]launch.SessionRef{"w": {Launcher: "tmux", ID: "@3", Name: "w"}}
	if former, err := RenameLabel(&p, held); err != nil || former != "" || p.Workspace != "clients" {
		t.Errorf("renamed with a tmux window recorded: %q, %v, %+v", former, err, p)
	}
}

// A worker spawned under its full former name before the rename is still
// meant by that name, beside a newer one spawned with it as its bare name.
func TestResolveNameExactFormerFullName(t *testing.T) {
	workers := []NamedWorker{{Name: "clients-db", Base: "clients-db"}, {Name: "shop-clients-db", Base: "clients-db"}}
	full, ok, err := ResolveName(workers, "clients-db", []string{"shop", "clients"})
	if err != nil || !ok || full != "clients-db" {
		t.Errorf("ResolveName = %q, %v, %v; want clients-db", full, ok, err)
	}
}
