package launch

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func projectionFake(calls *[]string, answer func(args string) ([]byte, error)) Agterm {
	return Agterm{Bin: "agtermctl", Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		*calls = append(*calls, joined)
		return answer(joined)
	}}
}

func okAnswer(string) ([]byte, error) { return []byte(`{"ok":true}`), nil }

func TestWindows(t *testing.T) {
	var calls []string
	a := projectionFake(&calls, func(args string) ([]byte, error) {
		switch args {
		case "window list --json":
			return []byte(`{"ok":true,"result":{"windows":[{"id":"W1","open":true},{"id":"W2","open":true}]}}`), nil
		case "tree --json --window W1":
			return []byte(`{"ok":true,"result":{"tree":{"workspaces":[{"id":"ws","sessions":[{"id":"A"},{"id":"B"}]}],"projections":[{"name":"app","sessions":["A"]}]}}}`), nil
		}
		return []byte(`{"ok":true,"result":{"tree":{"workspaces":[{"id":"ws2","sessions":[{"id":"C"}]}]}}}`), nil
	})
	got, err := a.Windows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Window{
		{ID: "W1", Sessions: []string{"A", "B"}, Projections: map[string][]string{"app": {"A"}}},
		{ID: "W2", Sessions: []string{"C"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestWindowsPartial(t *testing.T) {
	var calls []string
	a := projectionFake(&calls, func(args string) ([]byte, error) {
		switch args {
		case "window list --json":
			return []byte(`{"ok":true,"result":{"windows":[{"id":"W1","open":true},{"id":"W2","open":true}]}}`), nil
		case "tree --json --window W1":
			return nil, errors.New("boom")
		}
		return []byte(`{"ok":true,"result":{"tree":{"workspaces":[{"sessions":[{"id":"C"}]}]}}}`), nil
	})
	got, err := a.Windows(context.Background())
	if !errors.Is(err, ErrPartial) || len(got) != 1 || got[0].ID != "W2" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestProjectionCommands(t *testing.T) {
	var calls []string
	a := projectionFake(&calls, okAnswer)
	ctx := context.Background()
	if err := errors.Join(
		a.SetProjection(ctx, "W1", "app", []string{"A", "B"}),
		a.ShowProjection(ctx, "W1", "app"),
		a.DeleteProjection(ctx, "W1", "app"),
		a.ShowTree(ctx, "W1"),
	); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"sidebar projection set --window W1 --json -- app A B",
		"sidebar projection show --window W1 --json -- app",
		"sidebar projection delete --window W1 --json -- app",
		"sidebar mode tree --window W1 --json",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls:\n%s", strings.Join(calls, "\n"))
	}
}

func TestProjectionSocket(t *testing.T) {
	var calls []string
	a := projectionFake(&calls, okAnswer)
	a.Socket = "/tmp/s.sock"
	if err := a.SetProjection(context.Background(), "W1", "app", []string{"A"}); err != nil {
		t.Fatal(err)
	}
	if want := "sidebar projection set --window W1 --json --socket /tmp/s.sock -- app A"; calls[0] != want {
		t.Fatalf("got %q", calls[0])
	}
}

func TestSetProjectionOldAgterm(t *testing.T) {
	usage := exec.Command("sh", "-c", "exit 64").Run()
	var calls []string
	a := projectionFake(&calls, func(string) ([]byte, error) { return nil, usage })
	err := a.SetProjection(context.Background(), "W1", "app", []string{"A"})
	if !errors.Is(err, ErrNoProjections) {
		t.Fatalf("got %v", err)
	}
}
