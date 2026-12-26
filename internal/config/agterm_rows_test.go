package config

import (
	"encoding/json"
	"testing"
)

// The two switches of agterm's rows are on unless the file says false.
func TestAgtermRowSwitches(t *testing.T) {
	for _, c := range []struct {
		file          string
		shells, inRow bool
	}{
		{`{}`, true, true},
		{`{"up":{},"worker":{}}`, true, true},
		{`{"up":{"ignore_shells":true},"worker":{"info_line":true}}`, true, true},
		{`{"up":{"ignore_shells":false},"worker":{"info_line":false}}`, false, false},
	} {
		var cfg Config
		if err := json.Unmarshal([]byte(c.file), &cfg); err != nil {
			t.Fatal(err)
		}
		if got := cfg.UpIgnoreShells(); got != c.shells {
			t.Errorf("%s: UpIgnoreShells() = %v, want %v", c.file, got, c.shells)
		}
		if got := cfg.WorkerInfoLine(); got != c.inRow {
			t.Errorf("%s: WorkerInfoLine() = %v, want %v", c.file, got, c.inRow)
		}
	}
	if d := Defaults(); !d.UpIgnoreShells() || !d.WorkerInfoLine() {
		t.Error("the default config has one of the row switches off")
	}
}
