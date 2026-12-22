package spawn

import (
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// The worker's Record keeps the name as given with --name, before the prefix.
func TestWorkerRecordsKeepTheBaseName(t *testing.T) {
	req := WorkerRequest{Name: "proj-w1", BaseName: "w1", Cwd: "/r", Type: "docs", Size: "S"}
	recs := workerRecords(route.Decision{Kind: "worker"}, req, "/r", "main", 0, "sid", time.Now())
	if got := recs[len(recs)-1]; got.Name != "proj-w1" || got.BaseName != "w1" {
		t.Errorf("Record name %q, base %q, want proj-w1 and w1", got.Name, got.BaseName)
	}
}

// The session that ran qm spawn worker is on the worker's Record, and on the
// review Record a --type review session adds.
func TestWorkerRecordsNameTheSpawner(t *testing.T) {
	req := WorkerRequest{Name: "w1", Cwd: "/r", Type: "review", Size: "S", Spawner: "s-coord"}
	recs := workerRecords(route.Decision{Kind: "worker"}, req, "/r", "main", 1, "sid", time.Now())
	if len(recs) != 2 || recs[0].Session != "s-coord" || recs[1].Session != "s-coord" {
		t.Errorf("Records %+v, want the spawner as the session of both", recs)
	}
}
