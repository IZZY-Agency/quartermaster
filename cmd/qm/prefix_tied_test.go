package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

// tiedDry runs a dry qm spawn worker tied to a saved project with workspace
// ws and launcher, QM_WORKSPACE set to env; corrupt makes its state file
// unreadable.
func tiedDry(t *testing.T, ws, launcher, env string, corrupt bool) (int, string, string) {
	t.Helper()
	return tiedDryConfig(t, ws, launcher, env, corrupt, `{}`)
}

// tiedDryConfig is tiedDry with the config file's text.
func tiedDryConfig(t *testing.T, ws, launcher, env string, corrupt bool, config string) (int, string, string) {
	t.Helper()
	tiedRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, code, out, errs := prefixDry(t, "w1", func(string) string {
		p := up.Project{ID: up.ProjectID(tiedRoot), Root: tiedRoot, Workspace: ws, Launcher: launcher}
		if err := up.Save(p); err != nil {
			t.Fatal(err)
		}
		if corrupt {
			state, err := paths.StateDir()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(state, "projects", p.ID+".json"), []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("QM_PROJECT_ID", p.ID)
		t.Setenv("QM_WORKSPACE", env)
		return config
	})
	return code, out, errs
}

// Under tmux the prefix is QM_WORKSPACE when it is set, as before 0.6.3.
func TestSpawnTiedTmuxPrefixIsQMWorkspace(t *testing.T) {
	code, out, errs := tiedDry(t, "sess", "tmux", "try", false)
	if code != 0 || !strings.Contains(out, "\nname: try-w1\n") {
		t.Fatalf("exit %d, stderr %q, out:\n%s", code, errs, out)
	}
}

// Under agterm the prefix is the project's saved label, whatever
// QM_WORKSPACE an older coordinator still carries.
func TestSpawnTiedAgtermPrefixIsTheLabel(t *testing.T) {
	code, out, errs := tiedDry(t, "shop", "agterm", "clients", false)
	if code != 0 || !strings.Contains(out, "\nname: shop-w1\n") {
		t.Fatalf("exit %d, stderr %q, out:\n%s", code, errs, out)
	}
}

// A tied project whose state cannot be read gets no other prefix: an error
// says so, and nothing is spawned.
func TestSpawnTiedProjectUnreadableIsAnError(t *testing.T) {
	code, out, errs := tiedDry(t, "shop", "agterm", "clients", true)
	if code == 0 || !strings.Contains(errs, "was not read") || !strings.Contains(errs, "prefix") || strings.Contains(out, "\nname: ") {
		t.Fatalf("exit %d, stderr %q, out:\n%s", code, errs, out)
	}
}

// A worker that opens in tmux is named after QM_WORKSPACE, the tmux session,
// even when its project is an agterm one whose label was renamed.
func TestSpawnTmuxWorkerOfAnAgtermProjectIsNamedAfterQMWorkspace(t *testing.T) {
	code, out, errs := tiedDryConfig(t, "shop", "agterm", "clients", false, `{"launcher":"tmux"}`)
	if code != 0 || !strings.Contains(out, "\nname: clients-w1\n") || !strings.Contains(out, "tmux") {
		t.Fatalf("exit %d, stderr %q, out:\n%s", code, errs, out)
	}
}
