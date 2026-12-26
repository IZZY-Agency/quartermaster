package launch

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	fiveWindows = `{"ok":true,"result":{"windows":[{"id":"W1","open":true},{"id":"W2","open":true},{"id":"W3","open":true},{"id":"W4","open":false},{"id":"W5","open":true},{"id":"W6","open":true}]}}`
	qmsTree     = `{"ok":true,"result":{"tree":{"sidebarPanel":{"id":"P1","file":"/s/panel.html","state":"loaded"},"workspaces":[{"sessions":[
			{"id":"TAB-12","htmlOverlays":[{"file":"/q/questions.html"}]},
			{"id":"ROW","content":"page","htmlOverlays":[{"file":"/q/questions.html"}]}]}]}}}`
)

// fiveWindowsRunner has qm's panel in W1 and another in W2. W3 has one that
// names no file, W5 is not read, and W6 failed to load qm's.
func fiveWindowsRunner() *pageRunner {
	return &pageRunner{answers: map[string]string{
		"window list":             fiveWindows,
		"tree --json --window W1": qmsTree,
		"tree --json --window W2": `{"ok":true,"result":{"tree":{"sidebarPanel":{"file":"/other.html"}}}}`,
		"tree --json --window W3": `{"ok":true,"result":{"tree":{"sidebarPanel":{"id":"P3","state":"failed","error":"no file"}}}}`,
		"tree --json --window W5": `!hung`,
		"tree --json --window W6": `{"ok":true,"result":{"tree":{"sidebarPanel":{"id":"P6","file":"/s/panel.html","state":"failed"}}}}`,
	}}
}

func TestSidebarReadsTheWindows(t *testing.T) {
	v, err := Agterm{Bin: "agtermctl", Run: fiveWindowsRunner().run}.Sidebar(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/s/panel.html", "/other.html"}; !slices.Equal(v.Files, want) {
		t.Errorf("files %q", v.Files)
	}
	if !v.Shows("/s/panel.html") || v.Shows("/s/none.html") {
		t.Error("what is shown is wrong")
	}
	for id, want := range map[string]string{"TAB-12": "TAB-12", "TAB-1": "", "tab-12": "", "TAB-12\u202e": "", "": ""} {
		if got := v.Session(id); got != want {
			t.Errorf("session %q: %q, want %q", id, got, want)
		}
	}
	if got := v.PageRow("/q/questions.html"); got != "ROW" {
		t.Errorf("row %q", got)
	}
	if got := v.PageRow("/q/none.html"); got != "" {
		t.Errorf("row %q", got)
	}
}

func TestEachSidebarReadsAWindowRightBeforeIt(t *testing.T) {
	r := fiveWindowsRunner()
	err := Agterm{Bin: "agtermctl", Run: r.run}.EachSidebar(context.Background(), "/s/panel.html", func(_ context.Context, w string, ours bool) error {
		r.calls = append(r.calls, fmt.Sprint(w, " ", ours))
		if w == "W2" {
			return errors.New("W2 failed")
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "W2 failed") || !strings.Contains(err.Error(), "hung") {
		t.Errorf("error %v", err)
	}
	want := []string{
		"tree --json --window W1", "W1 true", "tree --json --window W2", "W2 false", "tree --json --window W3", "W3 false",
		"tree --json --window W5", "tree --json --window W6", "W6 false",
	}
	if len(r.calls) == 0 || !slices.Equal(r.calls[1:], want) {
		t.Errorf("calls %q", r.calls)
	}
}

func TestSidebarPanelCalls(t *testing.T) {
	r := &pageRunner{}
	a, ctx := Agterm{Bin: "agtermctl", Run: r.run}, context.Background()
	for _, err := range []error{
		a.OpenSidebarPanel(ctx, "/s/panel.html", 420, "W1"),
		a.ReloadSidebarPanel(ctx, "W1"),
		a.ExpandSidebarPanel(ctx, "W1"),
		a.CloseSidebarPanel(ctx, "W1"),
	} {
		if err != nil {
			t.Error(err)
		}
	}
	want := []string{
		"sidebar panel open --html /s/panel.html --height 420 --window W1 --json",
		"sidebar panel reload --window W1 --json",
		"sidebar panel expand --window W1 --json",
		"sidebar panel close --window W1 --json",
	}
	if !slices.Equal(r.calls, want) {
		t.Errorf("calls %q", r.calls)
	}
}

func TestSidebarPanelUnknownToAnOldAgterm(t *testing.T) {
	a := Agterm{Bin: "agtermctl", Run: func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		return Exec(ctx, "sh", "-c", "echo \"Error: Unexpected argument 'panel'\" >&2; exit 64")
	}}
	err := a.OpenSidebarPanel(context.Background(), "/s/panel.html", 420, "W1")
	var exit *exec.ExitError
	if !errors.Is(err, ErrNoPanels) || errors.As(err, &exit) {
		t.Errorf("%v", err)
	}
}

// A window that hangs, at its tree or at what is done with it, costs its own
// budget: the next one is still read and reloaded.
func TestAHungWindowDoesNotStarveTheOthers(t *testing.T) {
	old := windowBudget
	windowBudget = 100 * time.Millisecond
	t.Cleanup(func() { windowBudget = old })
	var reloaded []string
	a := Agterm{Bin: "agtermctl", Run: func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		switch j := strings.Join(args, " "); j {
		case "window list --json":
			return []byte(`{"ok":true,"result":{"windows":[{"id":"W1","open":true},{"id":"W2","open":true},{"id":"W3","open":true}]}}`), nil
		case "tree --json --window W1", "sidebar panel reload --window W2 --json":
			<-ctx.Done()
			return nil, ctx.Err()
		case "tree --json --window W2", "tree --json --window W3":
			return []byte(qmsTree), nil
		default:
			reloaded = append(reloaded, j)
			return []byte(`{"ok":true}`), nil
		}
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, err := a.Sidebar(ctx)
	if err != nil || !v.Shows("/s/panel.html") {
		t.Errorf("files %q, %v", v.Files, err)
	}
	err = a.EachSidebar(ctx, "/s/panel.html", func(ctx context.Context, w string, ours bool) error {
		return a.ReloadSidebarPanel(ctx, w)
	})
	if err == nil || ctx.Err() != nil {
		t.Errorf("err %v, deadline %v", err, ctx.Err())
	}
	if want := []string{"sidebar panel reload --window W3 --json"}; !slices.Equal(reloaded, want) {
		t.Errorf("reloaded %q, want %q", reloaded, want)
	}
}
