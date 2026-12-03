package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// repoFile reads a file by its path from the repository root.
func repoFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type pluginManifest struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
}

// marketplacePlugins are the plugins the marketplace lists, in its order:
// qm-worker is loaded by qm spawn worker and never listed.
var marketplacePlugins = []string{"qm-coordinator", "qm-teammate"}

func TestMarketplaceListsCoordinatorAndTeammate(t *testing.T) {
	var m struct {
		Name  string `json:"name"`
		Owner struct {
			Name string `json:"name"`
		} `json:"owner"`
		Plugins []struct {
			Name        string `json:"name"`
			Source      string `json:"source"`
			Description string `json:"description"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(repoFile(t, ".claude-plugin/marketplace.json"), &m); err != nil {
		t.Fatalf("marketplace.json: %v", err)
	}
	if m.Name != "quartermaster" || m.Owner.Name != "IZZY Agency" {
		t.Errorf("marketplace %q owned by %q, want quartermaster owned by IZZY Agency", m.Name, m.Owner.Name)
	}
	if len(m.Plugins) != len(marketplacePlugins) {
		t.Fatalf("%d plugins listed, want %v", len(m.Plugins), marketplacePlugins)
	}
	for i, p := range m.Plugins {
		want := marketplacePlugins[i]
		if p.Name != want || p.Source != "./plugins/"+want || p.Description == "" {
			t.Errorf("plugin entry %+v, want %s from ./plugins/%s with a description", p, want, want)
			continue
		}
		var pm pluginManifest
		if err := json.Unmarshal(repoFile(t, filepath.Join(p.Source, ".claude-plugin", "plugin.json")), &pm); err != nil {
			t.Fatalf("%s plugin.json: %v", p.Source, err)
		}
		if pm.Name != p.Name {
			t.Errorf("the source folder holds plugin %q, want %q", pm.Name, p.Name)
		}
	}
}

func TestPluginManifestsValid(t *testing.T) {
	for _, plugin := range pluginNames {
		var pm pluginManifest
		if err := json.Unmarshal(repoFile(t, filepath.Join("plugins", plugin, ".claude-plugin", "plugin.json")), &pm); err != nil {
			t.Fatalf("%s plugin.json: %v", plugin, err)
		}
		if pm.Name != plugin || pm.Version == "" || pm.Description == "" {
			t.Errorf("%s plugin.json: %+v, want its name, a version and a description", plugin, pm)
		}
		hs := loadHooks(t, plugin)
		if len(hs) == 0 {
			t.Errorf("%s: no hooks", plugin)
		}
		for _, h := range hs {
			hookName(t, h)
		}
	}
}
