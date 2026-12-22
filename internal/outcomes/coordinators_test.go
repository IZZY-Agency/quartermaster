package outcomes

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// The records below have the fields the real commands write: a worker Record
// names its spawner in Session, an up Record holds the session in
// ClaudeSession, and a hook's Record (a guard, an Agent review) holds the
// session that wrote it in Session.

// day is a time in the reported period; since is its start.
var since = time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)

var day = since.Add(time.Hour)

func spawnedAs(name, id, by string) route.Record {
	r := worker(name, "feature", "opus", "high")
	r.ClaudeSession, r.Session, r.TermLauncher, r.TermID, r.UpProject = id, by, "agterm", "T-"+id, "p-1"
	return r
}

func upRecord(action, id, role, detail string) route.Record {
	return route.Record{Kind: "up", Project: "/p", UpProject: "p-1", Action: action, ClaudeSession: id, Name: "p", Role: role, Detail: detail}
}

func guardBy(session string) route.Record {
	return route.Record{Kind: "guard", Session: session, Rule: "read-budget", Action: "denied"}
}

// coordinated builds the report of the period from since: every worker and
// session has a transcript of $1 that replied in it.
func coordinated(earlier, recs []route.Record) (ids []string, rep Report) {
	in := input(recs, nil)
	in.Earlier, in.Since = earlier, since
	in.Worker = func(r route.Record) (Transcript, bool) { return Transcript{Session: r.ClaudeSession, Cost: 1}, true }
	in.Session = func(id string) (Transcript, bool) { return Transcript{Session: id, Cost: 1, LastReply: day}, true }
	rep = Build(in)
	for _, c := range rep.Coordinators {
		ids = append(ids, c.Session)
	}
	return ids, rep
}

func TestCoordinatorsAreNamedByExactEvidence(t *testing.T) {
	restored := spawnedAs("a", "a-2", "b-1")
	restored.Replaces = "a-1"
	agent := agentReview("b-a", 1)
	agent.Session = "a-2"
	model := upRecord("fresh", "modelled", "", "")
	model.DefaultModel = "opus"
	for _, c := range []struct {
		name          string
		earlier, recs []route.Record
		want          []string
	}{
		{
			name:    "a worker is none, whatever it logged or spawned",
			earlier: []route.Record{spawnedAs("old", "old-1", "")},
			recs: []route.Record{guardBy("b-1"), spawnedAs("b", "b-1", "coord"), restored, guardBy("a-1"), agent,
				guardBy("old-1"), spawnedAs("c", "c-1", "old-1"), spawnedAs("d", "d-1", "a-1")},
			want: []string{"coord"},
		},
		{
			name: "a session that only logged a guard or an Agent review is none",
			recs: []route.Record{guardBy("plain"), func() route.Record { r := agentReview("x", 1); r.Session = "plain"; return r }()},
		},
		{
			name: "an up Record's role names one; a worker's and a roleless one do not",
			recs: []route.Record{upRecord("resume", "coord", "coordinator", ""), upRecord("resume", "w", "worker", ""), upRecord("down", "old", "", "")},
			want: []string{"coord"},
		},
		{
			name: "records from before the role: adopted as coordinator, or given qm's model",
			recs: []route.Record{upRecord("adopt", "adopted", "", "coordinator"), upRecord("adopt", "hand", "", "worker (hand-started)"), model},
			want: []string{"adopted", "modelled"},
		},
		{
			name:    "candidates come from the whole log",
			earlier: []route.Record{spawnedAs("x", "x-1", "spawner"), upRecord("adopt", "adopted", "", "coordinator")},
			want:    []string{"spawner", "adopted"},
		},
		{
			name: "a worker of this report adopted as the coordinator is charged once",
			recs: []route.Record{spawnedAs("a", "a-1", ""), upRecord("adopt", "a-1", "", "coordinator")},
		},
	} {
		if got, _ := coordinated(c.earlier, c.recs); !slices.Equal(got, c.want) {
			t.Errorf("%s: coordinators %v, want %v", c.name, got, c.want)
		}
	}
}

// A worker logged without its session id is measured by name; the session
// found for it is charged as the worker, not again as a coordinator.
func TestWorkerFoundByNameIsNoCoordinator(t *testing.T) {
	in := input([]route.Record{worker("a", "feature", "opus", "high"), upRecord("down", "s-a", "coordinator", "")}, nil)
	in.Worker = func(route.Record) (Transcript, bool) { return Transcript{Session: "s-a", Cost: 1}, true }
	in.Session = func(id string) (Transcript, bool) { return Transcript{Session: id, Cost: 1, LastReply: day}, true }
	if rep := Build(in); len(rep.Coordinators) != 0 || rep.Total != 1 {
		t.Errorf("coordinators %+v, total %v; want none and the worker's 1", rep.Coordinators, rep.Total)
	}
}

// qm down also closes a coordinator that last replied before --since: its cost
// is not of the days asked for. One with no reply at all has none to show.
func TestCoordinatorWithoutAReplyInThePeriodIsNotListed(t *testing.T) {
	in := input([]route.Record{upRecord("down", "idle", "coordinator", ""), upRecord("down", "busy", "coordinator", ""), upRecord("down", "silent", "coordinator", "")}, nil)
	in.Since = since
	last := map[string]time.Time{"idle": since.Add(-time.Hour), "busy": day}
	in.Session = func(id string) (Transcript, bool) { return Transcript{Session: id, Cost: 1, LastReply: last[id]}, true }
	rep := Build(in)
	if len(rep.Coordinators) != 1 || rep.Coordinators[0].Session != "busy" {
		t.Errorf("coordinators = %+v, want busy only", rep.Coordinators)
	}
}

func TestWorkersWithNoRecordedSpawnerAreCounted(t *testing.T) {
	// a restored worker whose first Record names no spawner, and its copy
	// does; b names none.
	copied := spawnedAs("a", "a-2", "coord")
	copied.Replaces = "a-1"
	_, rep := coordinated(nil, []route.Record{spawnedAs("a", "a-1", ""), copied, spawnedAs("b", "b-1", ""), spawnedAs("c", "c-1", "coord")})
	if got := written(rep); rep.NoSpawner != 1 || !strings.Contains(got, "1 worker(s) above have no recorded spawner") {
		t.Errorf("no spawner = %d:\n%s", rep.NoSpawner, got)
	}
	_, rep = coordinated(nil, []route.Record{spawnedAs("c", "c-1", "coord")})
	if got := written(rep); strings.Contains(got, "no recorded spawner") {
		t.Errorf("the line is printed with every spawner recorded:\n%s", got)
	}
}

// LastReply is the model's last reply: not a line another command appends
// later, nor a message Claude Code writes itself.
func TestLastReply(t *testing.T) {
	tr, err := ParseTranscript(strings.NewReader(`{"type":"assistant","timestamp":"2026-01-01T10:00:00Z","message":{"id":"a","model":"claude-opus-4"}}
{"type":"assistant","timestamp":"2026-01-01T11:00:00Z","message":{"id":"b","model":"claude-opus-4"}}
{"type":"assistant","timestamp":"2026-01-02T09:00:00Z","message":{"id":"c","model":"<synthetic>"}}
{"type":"system","timestamp":"2026-01-02T10:00:00Z"}
`))
	if want := time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC); err != nil || !tr.LastReply.Equal(want) {
		t.Errorf("last reply = %v, %v; want %v", tr.LastReply, err, want)
	}
}
