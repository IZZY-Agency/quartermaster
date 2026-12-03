package spawn

import (
	"os"
	"path/filepath"
	"testing"
)

// A plugin list that cannot be read is said in fixed words: the note goes into
// the decision's reasons, which hold no error text.
func TestLSPNoteHoldsNoErrorText(t *testing.T) {
	claudeDir := hermetic(t)
	mkdir(t, filepath.Join(claudeDir, "plugins"))
	if err := os.WriteFile(filepath.Join(claudeDir, "plugins", "installed_plugins.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, note := RepoLSP(repoWith(t, "a.go"))
	if note != "LSP plugin gopls-lsp not loaded: "+LSPListNotRead {
		t.Errorf("note = %q", note)
	}
}
