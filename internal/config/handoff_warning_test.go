package config

import (
	"encoding/json"
	"testing"
)

func TestHandoffWarning(t *testing.T) {
	for _, c := range []struct {
		file string
		want bool
	}{
		{`{}`, true},
		{`{"worker":{}}`, true},
		{`{"worker":{"handoff_warning":true}}`, true},
		{`{"worker":{"handoff_warning":false}}`, false},
	} {
		var cfg Config
		if err := json.Unmarshal([]byte(c.file), &cfg); err != nil {
			t.Fatal(err)
		}
		if got := cfg.HandoffWarning(); got != c.want {
			t.Errorf("%s: HandoffWarning() = %v, want %v", c.file, got, c.want)
		}
	}
	if !Defaults().HandoffWarning() {
		t.Error("the default config has the handoff warning off")
	}
}
