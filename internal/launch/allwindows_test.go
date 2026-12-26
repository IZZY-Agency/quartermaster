package launch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func ids(refs []SessionRef) []string {
	var out []string
	for _, r := range refs {
		out = append(out, r.ID)
	}
	return out
}

// Under agterm a recorded tab is found by its id in every workspace of every
// window: the name asked for is a label only and narrows nothing.
func TestAgtermSessionsReadsEveryWindowWhateverTheName(t *testing.T) {
	f := &fakeCtl{windows: make([][]*fakeSession, 2)}
	f.add(0, "s1", "coordinator", "")
	f.add(1, "s2", "task-1", "")
	a := Agterm{Bin: "agtermctl", Run: f.run}
	for _, name := range []string{"alpha", "some-other-workspace", ""} {
		got, err := a.Sessions(context.Background(), name)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if !slices.Equal(ids(got), []string{"s1", "s2"}) {
			t.Errorf("%q: listed %q, want both windows' tabs", name, ids(got))
		}
		for _, r := range got {
			if r.Launcher != "agterm" {
				t.Errorf("%q: %+v has no launcher", name, r)
			}
		}
	}
}

// A window that cannot be read makes the listing partial: the tabs read are
// returned, with an error that says so (ErrPartial), so a tab not among them
// is not known, never gone.
func TestAgtermSessionsWithAWindowUnreadIsPartial(t *testing.T) {
	f := &fakeCtl{windows: make([][]*fakeSession, 2), badTree: map[int]bool{1: true}}
	f.add(0, "s1", "coordinator", "")
	f.add(1, "s2", "task-1", "")
	got, err := (Agterm{Bin: "agtermctl", Run: f.run}).Sessions(context.Background(), "alpha")
	if !errors.Is(err, ErrPartial) {
		t.Fatalf("err %v, want ErrPartial", err)
	}
	if !slices.Equal(ids(got), []string{"s1"}) {
		t.Errorf("listed %q, want the window read", ids(got))
	}
}

// No window read at all is a failed listing, not a partial one.
func TestAgtermSessionsNoWindowReadFails(t *testing.T) {
	f := &fakeCtl{windows: make([][]*fakeSession, 2), badTree: map[int]bool{0: true, 1: true}}
	f.add(0, "s1", "coordinator", "")
	got, err := (Agterm{Bin: "agtermctl", Run: f.run}).Sessions(context.Background(), "alpha")
	if err == nil || errors.Is(err, ErrPartial) || len(got) != 0 {
		t.Errorf("got %v, %v; want a plain failure", got, err)
	}
}

// AllWorkspaces is every window's workspaces; partial as Sessions is.
func TestAgtermAllWorkspaces(t *testing.T) {
	f := &fakeCtl{windows: make([][]*fakeSession, 2)}
	f.add(0, "s1", "coordinator", "")
	f.add(1, "s2", "task-1", "")
	a := Agterm{Bin: "agtermctl", Run: f.run}
	wss, err := a.AllWorkspaces(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := FindSession(wss, "s2"); !ok {
		t.Errorf("s2 of the second window not found in %+v", wss)
	}
	f.badTree = map[int]bool{1: true}
	wss, err = a.AllWorkspaces(context.Background())
	if !errors.Is(err, ErrPartial) {
		t.Fatalf("err %v, want ErrPartial", err)
	}
	if _, ok := FindSession(wss, "s1"); !ok {
		t.Errorf("s1 of the window read not returned: %+v", wss)
	}
}

// rawAgterm answers window list with windows and every tree with tree.
func rawAgterm(windows, tree string) Runner {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) > 1 && args[0] == "window" && args[1] == "list" {
			return []byte(`{"ok":true,"result":{"windows":` + windows + `}}`), nil
		}
		return []byte(tree), nil
	}
}

// A hidden split reports split false but hasSplit true: its pane still runs,
// so the tab is Split. A tab with companions (sessions whose parent is it)
// is Companions: closing it closes them.
func TestAgtermHiddenSplitAndCompanions(t *testing.T) {
	tree := `{"ok":true,"result":{"tree":{"workspaces":[{"id":"w","name":"a","sessions":[` +
		`{"id":"s1","name":"hidden","split":false,"hasSplit":true},` +
		`{"id":"s2","name":"parent"},{"id":"s3","name":"companion","parent":"s2"},{"id":"s4","name":"plain"}]}]}}}`
	got, err := (Agterm{Bin: "agtermctl", Run: rawAgterm(`[{"id":"win0","open":true}]`, tree)}).Sessions(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]SessionRef{}
	for _, r := range got {
		by[r.ID] = r
	}
	if !by["s1"].Split || by["s4"].Split {
		t.Errorf("split: %+v", got)
	}
	if !by["s2"].Companions || by["s3"].Companions || by["s4"].Companions {
		t.Errorf("companions: %+v", got)
	}
}

// A closed window may still hold live sessions that no tree read shows: the
// listing is partial.
func TestAgtermClosedWindowMakesTheListingPartial(t *testing.T) {
	tree := `{"ok":true,"result":{"tree":{"workspaces":[{"id":"w","name":"a","sessions":[{"id":"s1","name":"x"}]}]}}}`
	got, err := (Agterm{Bin: "agtermctl", Run: rawAgterm(`[{"id":"win0","open":true},{"id":"win1","open":false}]`, tree)}).Sessions(context.Background(), "")
	if !errors.Is(err, ErrPartial) || !slices.Equal(ids(got), []string{"s1"}) {
		t.Errorf("got %q, %v; want s1 and ErrPartial", ids(got), err)
	}
}

// The closed window that makes a listing partial is named, by its name else
// its id, and the user is told to reopen it.
func TestAgtermClosedWindowIsNamed(t *testing.T) {
	tree := `{"ok":true,"result":{"tree":{"workspaces":[{"id":"w","name":"a","sessions":[{"id":"s1","name":"x"}]}]}}}`
	for list, want := range map[string]string{
		`[{"id":"win0","open":true},{"id":"win1","name":"window 2","open":false}]`: `agterm window "window 2" is closed: reopen it`,
		`[{"id":"win0","open":true},{"id":"win1","open":false}]`:                   `agterm window win1 is closed: reopen it`,
	} {
		_, err := (Agterm{Bin: "agtermctl", Run: rawAgterm(list, tree)}).Sessions(context.Background(), "")
		if !errors.Is(err, ErrPartial) || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want one that says %q", list, err, want)
		}
	}
}

// Every window closed: the frontmost one is read, and the closed windows are
// still named.
func TestAgtermOnlyClosedWindowsAreNamed(t *testing.T) {
	tree := `{"ok":true,"result":{"tree":{"workspaces":[{"id":"w","name":"a","sessions":[{"id":"s1","name":"x"}]}]}}}`
	_, err := (Agterm{Bin: "agtermctl", Run: rawAgterm(`[{"id":"win1","name":"window 2","open":false}]`, tree)}).Sessions(context.Background(), "")
	if !errors.Is(err, ErrPartial) || !strings.Contains(err.Error(), `agterm window "window 2" is closed: reopen it`) {
		t.Errorf("err %v, want one that names the closed window", err)
	}
}

// An agterm that lists no window at all, open or closed, and whose tree holds
// an empty list of workspaces, has been read whole: a recorded tab is gone. A
// list without the windows, a tree without its workspaces, or one that shows a
// workspace all the same, stays partial.
func TestAgtermNoWindowIsNotPartial(t *testing.T) {
	empty := `{"ok":true,"result":{"tree":{"workspaces":[]}}}`
	tabs := `{"ok":true,"result":{"tree":{"workspaces":[{"id":"w","name":"a","sessions":[{"id":"s1","name":"x"}]}]}}}`
	for name, c := range map[string]struct {
		windows, tree string
		partial       bool
	}{
		"no window":              {windows: `[]`, tree: empty},
		"no window list":         {windows: `null`, tree: empty, partial: true},
		"no window, but its tab": {windows: `[]`, tree: tabs, partial: true},
		"no tree":                {windows: `[]`, tree: `{"ok":true,"result":{}}`, partial: true},
		"no workspaces":          {windows: `[]`, tree: `{"ok":true,"result":{"tree":{}}}`, partial: true},
		"null workspaces":        {windows: `[]`, tree: `{"ok":true,"result":{"tree":{"workspaces":null}}}`, partial: true},
	} {
		_, err := (Agterm{Bin: "agtermctl", Run: rawAgterm(c.windows, c.tree)}).Sessions(context.Background(), "")
		if errors.Is(err, ErrPartial) != c.partial || (err != nil) != c.partial {
			t.Errorf("%s: err %v, want partial %v", name, err, c.partial)
		}
	}
}
