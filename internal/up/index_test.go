package up

import (
	"maps"
	"slices"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// The index gives a project the worker Records a scan for Tied gives it.
func TestWorkerIndexIsTied(t *testing.T) {
	recs := []route.Record{
		{Kind: "worker", UpProject: "a", ClaudeSession: "s1"},
		{Kind: "worker", UpProject: "b", ClaudeSession: "s2"},
		{Kind: "worker", ClaudeSession: "s3"},
		{Kind: "worker", UpProject: "a", ClaudeSession: "s4"},
		{Kind: "worker", UpProject: "a"},
		{Kind: "worker"},
		{Kind: "review", UpProject: "a", ClaudeSession: "s1"},
	}
	x := IndexWorkers(recs)
	for _, p := range []Project{
		{ID: "a"},
		{ID: "a", Adopted: map[string]AdoptedSession{"s2": {}, "s3": {}, "s4": {}, "": {}}},
		{ID: "b", Adopted: map[string]AdoptedSession{"s3": {}}},
		{ID: "c"},
	} {
		want := map[string]int{}
		for _, r := range recs {
			if r.Kind == "worker" && p.Tied(&r) {
				want[r.UpProject+"/"+r.ClaudeSession]++
			}
		}
		got := map[string]int{}
		for _, r := range x.Of(p) {
			got[r.UpProject+"/"+r.ClaudeSession]++
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s with %v: %v, want %v", p.ID, slices.Sorted(maps.Keys(p.Adopted)), got, want)
		}
	}
}
