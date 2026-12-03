package launch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// pageRunner answers agtermctl calls from a map of joined args prefixes and
// records every call.
type pageRunner struct {
	calls   []string
	answers map[string]string
}

func (r *pageRunner) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	j := strings.Join(args, " ")
	r.calls = append(r.calls, j)
	best := ""
	for k := range r.answers {
		if strings.HasPrefix(j, k) && len(k) > len(best) {
			best = k
		}
	}
	if v, ok := r.answers[best]; ok {
		if strings.HasPrefix(v, "!") {
			return nil, errors.New(v[1:])
		}
		return []byte(v), nil
	}
	return []byte(`{"ok":true,"result":{}}`), nil
}

const pageTree = `{"ok":true,"result":{"tree":{"workspaces":[{"id":"W","name":"w","sessions":[
 {"id":"C","name":"coord","surfaces":[{"kind":"right","paneID":"PANE-R"},{"kind":"left","paneID":"PANE-C"}]},
 {"id":"X","name":"Questions","parent":"C","content":"page","htmlOverlays":[{"file":"/s/other.html"}]},
 {"id":"N","name":"renamed","parent":"OUTER","content":"page","htmlOverlays":[{"file":"/s/page/questions.html"}]},
 {"id":"WORKER","name":"worker","surfaces":[{"kind":"left","paneID":"PANE-W"}],"htmlOverlays":[{"file":"/s/page/questions.html"}]},
 {"id":"Q","name":"Questions","parent":"C","content":"page","htmlOverlays":[{"file":"/s/page/questions.html"}]}]}]}}}`

// The row is found by its page file, wherever it sits and whatever its
// name; a row the owner named Questions is not qm's.
func TestPageSpot(t *testing.T) {
	r := &pageRunner{answers: map[string]string{"window list": `!no windows`, "tree": pageTree}}
	a := Agterm{Bin: "agtermctl", Run: r.run}
	s, err := a.PageSpot(context.Background(), "C", "/s/page/questions.html")
	if err != nil || !s.Found || !slices.Equal(s.Panes, []string{"PANE-C", "PANE-R"}) || !slices.Equal(s.Rows, []string{"N", "Q"}) || !slices.Equal(s.Panels, []string{"WORKER"}) {
		t.Fatalf("PageSpot = %+v, %v", s, err)
	}
	s, err = a.PageSpot(context.Background(), "GONE", "/s/none.html")
	if err != nil || s.Found || len(s.Rows) != 0 {
		t.Fatalf("a tab that is not listed: %+v, %v", s, err)
	}
	// A window that cannot be read gives no answer.
	r = &pageRunner{answers: map[string]string{"window list": `{"ok":true,"result":{"windows":[{"id":"W1","open":true},{"id":"W2","open":true}]}}`, "tree --json --window W2": `!boom`, "tree": pageTree}}
	a = Agterm{Bin: "agtermctl", Run: r.run}
	if _, err := a.PageSpot(context.Background(), "C", "/s/page/questions.html"); err == nil {
		t.Error("a window not read: no error")
	}
}

func TestPageCalls(t *testing.T) {
	r := &pageRunner{answers: map[string]string{
		"session overlay open": `{"ok":true,"result":{"id":"ROW","parent":"C"}}`,
		"msg read":             `{"ok":true,"result":{"messages":[{"id":"m1","to":"C:P","ts":1,"body":"{}"},{"id":"m2","to":"C:P","ts":2,"body":"x"}],"remaining":0}}`,
	}}
	a := Agterm{Bin: "agtermctl", Run: r.run, Socket: "/s/a.sock"}
	ctx := context.Background()
	row, err := a.OpenCompanion(ctx, "/s/page/q.html", "C")
	if err != nil || row != "ROW" {
		t.Fatalf("OpenCompanion = %q, %v", row, err)
	}
	_ = a.ReloadPage(ctx, "ROW")
	_ = a.Rename(ctx, "ROW", "Questions")
	_ = a.Info(ctx, "ROW", "2 open\n")
	_ = a.Status(ctx, "ROW", "blocked")
	_ = a.NotifySession(ctx, "ROW", "Questions", "-blocking\x07")
	_ = a.OpenPanel(ctx, "/s/page/q.html", "S", 70)
	mail, err := a.ReadMail(ctx, "C:P")
	if err != nil || len(mail) != 2 || mail[1].Body != "x" {
		t.Fatalf("ReadMail = %+v, %v", mail, err)
	}
	_ = a.AckMail(ctx, "C:P", []string{"m1", "m2"})
	_ = a.AckMail(ctx, "C:P", nil)
	const sock = " --socket /s/a.sock"
	want := []string{
		"session overlay open --html /s/page/q.html --cwd /s/page --companion --js --target C --json" + sock,
		"session overlay reload --target ROW --json" + sock,
		"session rename Questions --target ROW --json" + sock,
		"session info 2 open --target ROW --json" + sock,
		"session status blocked --target ROW --json" + sock,
		"notify  -blocking --title Questions --target ROW --json" + sock,
		"session overlay open --html /s/page/q.html --cwd /s/page --js --size-percent 70 --target S --json" + sock,
		"msg read --as C:P --json" + sock,
		"msg ack m1 m2 --as C:P --json" + sock,
	}
	if !slices.Equal(r.calls, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(r.calls, "\n"), strings.Join(want, "\n"))
	}
}
