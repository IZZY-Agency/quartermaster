package outcomes

import "github.com/IZZY-Agency/quartermaster/internal/route"

// Coordinators are the sessions the decision log names as a coordinator, in the
// order it first does: qm up logged the session as a project's coordinator, or
// it ran qm spawn worker. Nothing else says so: a worker logs Records too. A
// session with a worker Record of its own is a worker, whatever names it.
func Coordinators(log []route.Record) []string {
	worker := map[string]bool{}
	for _, r := range log {
		if r.Kind == "worker" {
			worker[r.ClaudeSession], worker[r.Replaces] = true, true
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range log {
		id := ""
		switch {
		case r.Kind == "worker":
			id = r.Session // the spawner
		// A Record from before qm logged the role: qm up adopted the session
		// as the coordinator, or gave it qm's model for one it started.
		case r.Kind == "up" && (r.Role == route.CoordinatorRole || r.DefaultModel != "" ||
			r.Action == route.AdoptAction && r.Detail == route.CoordinatorRole):
			id = r.ClaudeSession
		}
		if id != "" && !worker[id] && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
