package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpProjection(t *testing.T) {
	for content, want := range map[string]bool{
		`{}`:                          true,
		`{"up":{}}`:                   true,
		`{"up":{"projection":true}}`:  true,
		`{"up":{"projection":false}}`: false,
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := LoadFrom(path)
		if err != nil {
			t.Fatalf("%s: %v", content, err)
		}
		if got := c.UpProjection(); got != want {
			t.Errorf("%s: UpProjection %v, want %v", content, got, want)
		}
	}
}
