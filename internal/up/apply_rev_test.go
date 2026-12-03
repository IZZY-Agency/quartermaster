package up

import (
	"context"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// A restore that stamps the identity of a recorded MCP file (a record with
// none) logs it as the worker's newest Record, so the next restore compares
// with it and not by path alone (round 4, finding 7).
func TestUpResumePersistsTheStampedMCPIdentity(t *testing.T) {
	var logged []route.Record
	f := &fakeAgterm{ws: "repo"}
	d := upDeps(t, f, &logged)
	d.MCPRestore = func(prof route.Profile, _ string) (route.Profile, string) {
		prof.MCP = []route.MCPServer{{Name: "tracker", Config: "/cfg/tracker.json", Rev: "v2:sha256:aa"}}
		return prof, ""
	}
	w := newWorld(t)
	rec := profiled(w, warmID, "w-warm", "warm", now.Add(-time.Hour))
	rec.Decision.Profile.MCP = []route.MCPServer{{Name: "tracker", Config: "tracker.json"}}
	steps := w.plan(t, []route.Record{rec}, []claudecode.Proc{{PID: 301, Cmd: "claude -n repo-coord"}})
	outs := Apply(context.Background(), &w.project, steps, d)
	if o := outcomeOf(t, outs, "w-warm"); o.Err != nil || o.Step.Action != Resume {
		t.Fatalf("outcome = %+v", o)
	}
	var got *route.Record
	for i := range logged {
		if logged[i].Kind == "worker" && logged[i].ClaudeSession == warmID {
			got = &logged[i]
		}
	}
	if got == nil {
		t.Fatalf("no worker Record logged for the resumed session: %+v", logged)
	}
	m := got.Decision.Profile.MCP
	if len(m) != 1 || m[0].Rev != "v2:sha256:aa" || m[0].Config != "/cfg/tracker.json" {
		t.Errorf("logged MCP = %+v, want the stamped server", m)
	}
	if rec.Decision.Profile.MCP[0].Rev != "" {
		t.Errorf("the old Record changed: %+v", rec.Decision.Profile.MCP)
	}
}
