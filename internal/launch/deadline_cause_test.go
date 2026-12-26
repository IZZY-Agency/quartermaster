package launch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The default bound is for an agterm that hangs, not a limit on its speed.
func TestTheDefaultDeadline(t *testing.T) {
	if CallDeadline != 30*time.Second {
		t.Errorf("CallDeadline = %v, want 30s", CallDeadline)
	}
}

// A listing keeps a timeout as its cause beside whatever else was wrong.
func TestAListingKeepsATimeout(t *testing.T) {
	tree := `{"ok":true,"result":{"tree":{"workspaces":[]}}}`
	for name, c := range map[string]struct {
		windows string // "" never answers the window list
		trees   map[string]string
		also    string // the other fault, still named
	}{
		"after a closed window": {
			windows: `[{"id":"a","open":true},{"id":"c","name":"notes","open":false},{"id":"b","open":true}]`,
			trees:   map[string]string{"a": tree},
			also:    `window "notes" is closed`,
		},
		"after another window's error": {
			windows: `[{"id":"a","open":true},{"id":"x","open":true},{"id":"b","open":true}]`,
			trees:   map[string]string{"a": tree, "x": `{"ok":false,"error":"boom"}`},
			also:    "boom",
		},
		"the window list, then the frontmost window fails": {
			trees: map[string]string{"": `{"ok":false,"error":"boom"}`},
			also:  "boom",
		},
	} {
		t.Run(name, func(t *testing.T) {
			shortCalls(t, 20*time.Millisecond)
			a := Agterm{Bin: "agtermctl", Run: func(ctx context.Context, _ string, args ...string) ([]byte, error) {
				if args[0] == "window" {
					if c.windows != "" {
						return []byte(`{"ok":true,"result":{"windows":` + c.windows + `}}`), nil
					}
				} else {
					id := ""
					if i := slices.Index(args, "--window"); i >= 0 {
						id = args[i+1]
					}
					if out, ok := c.trees[id]; ok {
						return []byte(out), nil
					}
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}}
			_, err := a.Sessions(context.Background(), "")
			if !errors.Is(err, ErrNoAnswer) {
				t.Fatalf("err %v, want one that is ErrNoAnswer", err)
			}
			for _, want := range []string{"agterm did not answer in", c.also} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err %q, want %q", err, want)
				}
			}
		})
	}
}
