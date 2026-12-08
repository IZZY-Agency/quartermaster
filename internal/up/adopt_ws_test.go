package up

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/launch"
)

// Under agterm, adoption moves no tab, creates no workspace and finds a tab
// by its id (#164): the project's workspace is a label, the folder's name.

// noTabMoved fails when agterm was asked to move a tab or make a workspace.
func (w *adoptWorld) noTabMoved(t *testing.T) {
	t.Helper()
	for _, c := range w.agterm.calls {
		if strings.HasPrefix(c, "session move") || strings.HasPrefix(c, "workspace new") {
			t.Fatalf("agterm was asked to move or make: %q", w.agterm.calls)
		}
	}
}

// moveLine says whether the printed plan has a line that moves a tab.
func moveLine(plan string) bool {
	return slices.ContainsFunc(strings.Split(plan, "\n"), func(l string) bool { return strings.HasPrefix(l, "move ") })
}

func TestAdoptAgtermWorkerInAnotherWorkspaceIsNotMoved(t *testing.T) {
	w := newAdoptWorld(t)
	w.inOther()
	ap := w.adopt(t, allThree)
	plan := RenderAdopt(ap)
	t.Logf("plan:\n%s", plan)
	if moveLine(plan) {
		t.Fatalf("the plan moves a tab:\n%s", plan)
	}
	w.noTabMoved(t)
	p, _, _ := Load(w.repo)
	if got := p.Sessions[adHand]; got != (launch.SessionRef{Launcher: "agterm", ID: "s-h", Name: "w-hand", Adopted: true}) {
		t.Fatalf("worker ref %+v, want its tab s-h where it is", got)
	}
	if !w.agterm.has("session restore --none --target s-h --json") {
		t.Fatalf("s-h not pinned: %q", w.agterm.calls)
	}
}

// The saved workspace is the folder's name, as a first run saves it, not the
// name of the workspace the coordinator's tab is in.
func TestAdoptAgtermSavesTheFolderNameAsLabel(t *testing.T) {
	w := newAdoptWorld(t)
	w.adopt(t, allThree)
	p, _, _ := Load(w.repo)
	if p.Workspace != "repo" || p.Launcher != "agterm" || p.Coordinator.Name != "proj-coord" {
		t.Fatalf("project workspace %q, launcher %q, coordinator %q", p.Workspace, p.Launcher, p.Coordinator.Name)
	}

	// A coordinator with no safe name is named after the label.
	w = newAdoptWorld(t)
	w.session(t, 411, adCoord, w.repo, "proj coord")
	ap := w.adopt(t, allThree)
	if ap.Project.Coordinator.Name != "repo-coord" || !notesHold(ap.Notes, "coordinator named repo-coord") {
		t.Fatalf("name %q, notes %q", ap.Project.Coordinator.Name, ap.Notes)
	}

	// A label another project saved gets the hash, as on a first run.
	w = newAdoptWorld(t)
	w.all = []Project{{ID: "repo-1a2b3c4d", Root: "/elsewhere/repo", Workspace: "repo"}}
	ap = w.adopt(t, allThree)
	if want := WorkspaceName(w.repo, func(n string) bool { return n == "repo" }); ap.Project.Workspace != want || want == "repo" {
		t.Fatalf("label %q, want %q", ap.Project.Workspace, want)
	}
}

// A coordinator whose workspace another project saved, or whose workspace's
// name two workspaces carry, is adopted with its tab.
func TestAdoptAgtermCoordinatorInASharedWorkspace(t *testing.T) {
	for name, mod := range map[string]func(w *adoptWorld){
		"saved by another project": func(w *adoptWorld) {
			w.all = []Project{{ID: "elsewhere-1a2b3c4d", Root: "/elsewhere", Workspace: "proj", Launcher: "agterm"}}
		},
		"two of the name": func(w *adoptWorld) {
			w.agterm.ws = append(w.agterm.ws, launch.Workspace{ID: "ws-3", Name: "proj"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newAdoptWorld(t)
			mod(w)
			w.adopt(t, allThree)
			p, ok, _ := Load(w.repo)
			if !ok || p.Launcher != "agterm" {
				t.Fatalf("project %+v", p)
			}
			for id, tab := range map[string]string{adCoord: "s-c", adQM: "s-q", adHand: "s-h"} {
				if p.Sessions[id].ID != tab {
					t.Fatalf("sessions[%s] = %+v, want %s", id, p.Sessions[id], tab)
				}
			}
			w.noTabMoved(t)
		})
	}
}

// Sessions of two projects in one workspace are each adopted into their own
// project, and neither takes the other's tab.
func TestAdoptAgtermTwoProjectsInOneWorkspace(t *testing.T) {
	const adOther = "00000000-0000-4000-8000-000000000415"
	setup := func(t *testing.T, tab string) (*adoptWorld, string) {
		w := newAdoptWorld(t)
		dir := filepath.Join(w.root, "elsewhere")
		w.session(t, 415, adOther, dir, "else-coord")
		w.transcript(t, adOther, now.Add(-time.Hour))
		w.procs = append(w.procs, claudecode.Proc{PID: 415, PPID: 1, Cmd: "claude -n else-coord"})
		w.term[415] = claudecode.TermEnv{AgtermSession: tab}
		w.agterm.ws[0].Sessions = append(w.agterm.ws[0].Sessions, launch.SessionRef{ID: "s-e", Name: "else-coord"})
		w.agterm.fg["s-e"], w.agterm.cwd["s-e"] = []string{"claude", "-n", "else-coord"}, dir
		w.adopt(t, allThree)
		return w, dir
	}
	adoptOther := func(t *testing.T, w *adoptWorld, dir string) Project {
		t.Helper()
		all, err := All()
		if err != nil {
			t.Fatal(err)
		}
		cands := Detect(dir, all, w.recs, DetectEnv{
			Procs: w.procs, Live: w.live(t), Worktrees: []string{dir},
			TranscriptPath: w.transcriptPath,
		}).Candidates
		ap, err := PlanAdopt(context.Background(), dir, all, cands, Choice{Coordinator: adOther}, nil, false, w.deps())
		if err != nil {
			t.Fatalf("second project: %v", err)
		}
		if err := Adopt(context.Background(), &ap, w.deps()); err != nil {
			t.Fatal(err)
		}
		p, ok, err := Load(dir)
		if err != nil || !ok {
			t.Fatalf("second project not saved: %v", err)
		}
		return p
	}
	firstHolds := func(t *testing.T, w *adoptWorld) {
		t.Helper()
		p, _, _ := Load(w.repo)
		for id, tab := range map[string]string{adCoord: "s-c", adQM: "s-q", adHand: "s-h"} {
			if p.Sessions[id].ID != tab {
				t.Fatalf("first project sessions[%s] = %+v, want %s", id, p.Sessions[id], tab)
			}
		}
	}

	t.Run("each its own tab", func(t *testing.T) {
		w, dir := setup(t, "s-e")
		q := adoptOther(t, w, dir)
		if q.Workspace != "elsewhere" || q.Sessions[adOther].ID != "s-e" || len(q.Sessions) != 1 {
			t.Fatalf("second project %+v", q)
		}
		firstHolds(t, w)
		w.noTabMoved(t)
	})
	t.Run("an inherited tab id takes nothing", func(t *testing.T) {
		// The second coordinator's environment names the first one's tab.
		w, dir := setup(t, "s-c")
		q := adoptOther(t, w, dir)
		if len(q.Sessions) != 0 {
			t.Fatalf("second project took a tab: %+v", q.Sessions)
		}
		firstHolds(t, w)
	})
}

// The later adoption records a worker's tab wherever it is, by its id: no
// workspace carries the project's label.
func TestAdoptWorkersRecordsATabInAnotherWorkspace(t *testing.T) {
	w, p := laterWorld(t)
	p.Workspace = "repo"
	if err := Save(p); err != nil {
		t.Fatal(err)
	}
	w.all = []Project{p}
	w.side(t) // 414 sits in workspace other (ws-2)
	ap := w.laterPlan(t, p, adSide)
	if plan := RenderAdopt(ap); moveLine(plan) || ap.Project.Sessions[adSide].ID != "s-x" {
		t.Fatalf("refs %+v, plan:\n%s", ap.Project.Sessions, plan)
	}
	if err := Adopt(context.Background(), &ap, w.deps()); err != nil {
		t.Fatal(err)
	}
	cur, _, _ := LoadID(p.ID)
	if cur.Sessions[adSide].ID != "s-x" || cur.Workspace != "repo" {
		t.Fatalf("saved %+v", cur)
	}
	w.noTabMoved(t)
	if !w.agterm.has("session restore --none --target s-x --json") {
		t.Fatalf("s-x not pinned: %q", w.agterm.calls)
	}
}

// After the confirmation a tab is checked again as a tab: one moved to
// another workspace meanwhile is still the session's, one renamed or closed
// is not.
func TestAdoptRecheckComparesTheTab(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(ws []launch.Workspace)
		kept   bool
		note   string
	}{
		"moved": {change: func(ws []launch.Workspace) {
			ws[0].Sessions = slices.DeleteFunc(ws[0].Sessions, func(s launch.SessionRef) bool { return s.ID == "s-h" })
			ws[1].Sessions = append(ws[1].Sessions, launch.SessionRef{ID: "s-h", Name: "w-hand"})
		}, kept: true},
		"renamed": {change: func(ws []launch.Workspace) {
			i := slices.IndexFunc(ws[0].Sessions, func(s launch.SessionRef) bool { return s.ID == "s-h" })
			ws[0].Sessions[i].Name = "build"
		}, note: "its agterm tab s-h was renamed"},
		"closed": {change: func(ws []launch.Workspace) {
			ws[0].Sessions = slices.DeleteFunc(ws[0].Sessions, func(s launch.SessionRef) bool { return s.ID == "s-h" })
		}, note: "its agterm tab s-h is no longer listed"},
	} {
		t.Run(name, func(t *testing.T) {
			w, p := laterWorld(t)
			ap := w.laterPlan(t, p, adHand)
			if ap.Project.Sessions[adHand].ID != "s-h" {
				t.Fatalf("planned ref %+v", ap.Project.Sessions)
			}
			tc.change(w.agterm.ws)
			if err := Adopt(context.Background(), &ap, w.deps()); err != nil {
				t.Fatal(err)
			}
			cur, _, _ := LoadID(p.ID)
			if _, ok := cur.Sessions[adHand]; ok != tc.kept {
				t.Fatalf("ref recorded %v, want %v (notes %q)", ok, tc.kept, ap.Notes)
			}
			if tc.note != "" && !notesHold(ap.Notes, tc.note) {
				t.Fatalf("notes %q", ap.Notes)
			}
			w.noTabMoved(t)
		})
	}
}

// withRecordedTab gives w-qm's worker Record the agterm tab tab, as qm spawn
// worker records it, and lets adoption read the decision log.
func (w *adoptWorld) withRecordedTab(tab string) {
	w.recs[0].TermLauncher, w.recs[0].TermID = "agterm", tab
	w.readRecords = true
}

// seeded is the terminal session a restore would give w-qm in the saved
// project (its ref, else its worker Record's unless dropped).
func (w *adoptWorld) seeded(t *testing.T, id string) launch.SessionRef {
	t.Helper()
	cur, ok, err := LoadID(id)
	if err != nil || !ok {
		t.Fatalf("project not saved: %v", err)
	}
	return effectiveSessions(cur, append(slices.Clone(w.recs), w.logged...))[adQM]
}

// agterm unreadable after the confirmation: no tab is recorded or pinned,
// and the session is marked dropped so its worker Record does not give the
// tab back.
func TestAdoptRecheckAgtermUnreadable(t *testing.T) {
	w, p := laterWorld(t)
	w.withRecordedTab("s-q")
	ap := w.laterPlan(t, p, adQM)
	if ap.Project.Sessions[adQM].ID != "s-q" {
		t.Fatalf("planned ref %+v", ap.Project.Sessions)
	}
	w.agterm.fail = map[string]bool{"tree": true}
	if err := Adopt(context.Background(), &ap, w.deps()); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(w.agterm.verbs(), "session restore") || !notesHold(ap.Notes, "could not be checked again") {
		t.Fatalf("calls %q, notes %q", w.agterm.calls, ap.Notes)
	}
	if got := w.seeded(t, p.ID); got.ID != "" {
		t.Fatalf("the worker Record gives the tab back: %+v", got)
	}
}

// unreadWindow makes agterm window win1 unreadable and puts the tabs with
// ids there: a listing is then partial, and those tabs not in it.
func (w *adoptWorld) unreadWindow(tabs ...string) {
	if w.agterm.other == nil {
		w.agterm.other = map[string][]launch.Workspace{}
	}
	w.agterm.other["win1"] = nil
	w.agterm.failWin = map[string]bool{"win1": true}
	for i := range w.agterm.ws {
		w.agterm.ws[i].Sessions = slices.DeleteFunc(w.agterm.ws[i].Sessions, func(s launch.SessionRef) bool { return slices.Contains(tabs, s.ID) })
	}
}

// A tab not found while agterm was read only in part is not known: no ref is
// recorded and a note says why. The session is not marked dropped when its
// worker Record names that very tab and no other session holds it, so the
// tab is not lost on that basis; any other tab a Record names is dropped.
func TestAdoptPartialReadLeavesAMissingTabUnknown(t *testing.T) {
	for name, tc := range map[string]struct {
		recorded string
		foreign  bool // another project records the tab for its own session
		keep     bool
	}{
		"the Record names the tab":       {recorded: "s-q", keep: true},
		"the Record names another tab":   {recorded: "s-old"},
		"the tab is another project's":   {recorded: "s-q", foreign: true},
		"the Record names no tab at all": {},
	} {
		t.Run(name, func(t *testing.T) {
			w := newAdoptWorld(t)
			w.unreadWindow("s-q")
			w.withRecordedTab(tc.recorded)
			if tc.foreign {
				o := Project{ID: ProjectID("/else"), Root: "/else", Workspace: "else", Launcher: "agterm",
					Sessions: map[string]launch.SessionRef{"their-session": {Launcher: "agterm", ID: "s-q", Name: "theirs"}}}
				if err := Save(o); err != nil {
					t.Fatal(err)
				}
				w.all = []Project{o}
			}
			ap := w.adopt(t, allThree)
			p, _, _ := Load(w.repo)
			if _, ok := p.Sessions[adQM]; ok || !notesHold(ap.Notes, "w-qm: its agterm tab s-q is not in the agterm windows read") {
				t.Fatalf("sessions %+v, notes %q", p.Sessions, ap.Notes)
			}
			if p.Dropped[adQM] == tc.keep {
				t.Fatalf("dropped %v, want %v", p.Dropped[adQM], !tc.keep)
			}
			if got := w.seeded(t, p.ID); (got.ID == "s-q") != tc.keep || (!tc.keep && got.ID != "") {
				t.Fatalf("seeded %+v", got)
			}
			if p.Sessions[adCoord].ID != "s-c" || p.Sessions[adHand].ID != "s-h" {
				t.Fatalf("the tabs read were not recorded: %+v", p.Sessions)
			}
		})
	}
}

// The coordinator's tab in an unread window: it is adopted with no tab, but
// the project is an agterm one, so the workers' tabs are still read: one
// read is recorded, one in the unread window is unknown as above.
func TestAdoptPartialReadCoordinatorUnknown(t *testing.T) {
	w := newAdoptWorld(t)
	w.unreadWindow("s-c", "s-q")
	w.withRecordedTab("s-q")
	ap := w.adopt(t, allThree)
	p, _, _ := Load(w.repo)
	if p.Launcher != "agterm" || !notesHold(ap.Notes, "proj-coord: its agterm tab s-c is not in the agterm windows read") {
		t.Fatalf("launcher %q, notes %q", p.Launcher, ap.Notes)
	}
	if _, ok := p.Sessions[adCoord]; ok || p.Sessions[adHand].ID != "s-h" {
		t.Fatalf("sessions %+v", p.Sessions)
	}
	if p.Dropped[adQM] || p.Dropped[adCoord] {
		t.Fatalf("dropped %v", p.Dropped)
	}
}

// The same after the confirmation: a planned tab not in a partial read is
// not recorded, and dropped only when its Record names another tab; a
// planned tab the read lists is checked and recorded as usual.
func TestAdoptRecheckPartialRead(t *testing.T) {
	for name, tc := range map[string]struct {
		recorded string
		keep     bool
	}{
		"the Record names the tab":     {recorded: "s-q", keep: true},
		"the Record names another tab": {recorded: "s-old"},
	} {
		t.Run(name, func(t *testing.T) {
			w, p := laterWorld(t)
			w.withRecordedTab(tc.recorded)
			ap := w.laterPlan(t, p, adQM, adHand)
			if ap.Project.Sessions[adQM].ID != "s-q" || ap.Project.Sessions[adHand].ID != "s-h" {
				t.Fatalf("planned refs %+v", ap.Project.Sessions)
			}
			w.unreadWindow("s-q")
			if err := Adopt(context.Background(), &ap, w.deps()); err != nil {
				t.Fatal(err)
			}
			cur, _, _ := LoadID(p.ID)
			if _, ok := cur.Sessions[adQM]; ok || cur.Dropped[adQM] == tc.keep {
				t.Fatalf("sessions %+v, dropped %v", cur.Sessions, cur.Dropped)
			}
			if !notesHold(ap.Notes, "w-qm: its agterm tab s-q is not in the agterm windows read") {
				t.Fatalf("notes %q", ap.Notes)
			}
			if cur.Sessions[adHand].ID != "s-h" {
				t.Fatalf("the tab read was not recorded: %+v", cur.Sessions)
			}
		})
	}
}

// A tab listed twice in one read (moved from one window to another while
// agterm's windows were read one after the other) is not recorded: which
// entry is current is not known. At the plan, and after the confirmation.
func TestAdoptTabListedTwice(t *testing.T) {
	twice := func(w *adoptWorld) {
		w.agterm.other = map[string][]launch.Workspace{"win1": {{ID: "ws-9", Name: "far", Sessions: []launch.SessionRef{{ID: "s-h", Name: "build"}}}}}
	}
	w := newAdoptWorld(t)
	twice(w)
	ap := w.adopt(t, allThree)
	if _, ok := ap.Project.Sessions[adHand]; ok || !notesHold(ap.Notes, "w-hand: its agterm tab s-h is listed twice") {
		t.Fatalf("plan: sessions %+v, notes %q", ap.Project.Sessions, ap.Notes)
	}

	w, p := laterWorld(t)
	ap = w.laterPlan(t, p, adHand)
	if ap.Project.Sessions[adHand].ID != "s-h" {
		t.Fatalf("planned ref %+v", ap.Project.Sessions)
	}
	twice(w)
	if err := Adopt(context.Background(), &ap, w.deps()); err != nil {
		t.Fatal(err)
	}
	cur, _, _ := LoadID(p.ID)
	if _, ok := cur.Sessions[adHand]; ok || slices.Contains(ap.Pins, "s-h") || !notesHold(ap.Notes, "w-hand: its agterm tab s-h is listed twice") {
		t.Fatalf("recheck: sessions %+v, pins %v, notes %q", cur.Sessions, ap.Pins, ap.Notes)
	}
}

// A label whose hashed fallback another project saved too gets a longer
// hash, so a run again can succeed; WorkspaceName keeps its short hash.
func TestWorkspaceNameFallbackTaken(t *testing.T) {
	root := "/x/repo"
	short := "repo-" + rootHash(root)[:4]
	if got := WorkspaceName(root, func(string) bool { return true }); got != short {
		t.Fatalf("WorkspaceName %q, want %q", got, short)
	}
	if got := FreeWorkspaceName(root, func(n string) bool { return n == "repo" }); got != short {
		t.Fatalf("FreeWorkspaceName %q, want %q", got, short)
	}
	got := FreeWorkspaceName(root, func(n string) bool { return n == "repo" || n == short })
	if got == "repo" || got == short || !strings.HasPrefix(got, "repo-"+rootHash(root)[:4]) {
		t.Fatalf("label %q", got)
	}
}

// What adoption saves is what restore and qm down use: tabs in other
// workspaces and other windows are found by their id, reused and closed.
func TestAdoptedTabsElsewhereAreReusedAndClosed(t *testing.T) {
	w := newAdoptWorld(t)
	w.inOther() // w-hand's tab s-h in workspace other
	// w-qm's tab s-q in workspace far of a second window.
	w.agterm.ws[0].Sessions = slices.DeleteFunc(w.agterm.ws[0].Sessions, func(s launch.SessionRef) bool { return s.ID == "s-q" })
	w.agterm.other = map[string][]launch.Workspace{"win1": {{ID: "ws-9", Name: "far", Sessions: []launch.SessionRef{{ID: "s-q", Name: "w-qm"}}}}}
	w.adopt(t, allThree)
	p, _, _ := Load(w.repo)
	for id, tab := range map[string]string{adCoord: "s-c", adQM: "s-q", adHand: "s-h"} {
		if p.Sessions[id].ID != tab {
			t.Fatalf("sessions[%s] = %+v, want %s", id, p.Sessions[id], tab)
		}
	}

	// The hand-started worker exits; its tab is an idle shell, which qm up
	// reuses where it is.
	hand := w.procs[2]
	w.procs = w.procs[:2]
	w.agterm.idle = map[string]bool{"s-h": true}
	recs := append(slices.Clone(w.recs), w.logged...)
	trusted := func(string) (bool, error) { return true, nil }
	cands, err := Gather(&p, recs, Env{Now: now, Live: w.live(t), TranscriptPath: w.transcriptPath, Trusted: trusted})
	if err != nil {
		t.Fatal(err)
	}
	steps := Plan(cands, false, now)
	ag := launch.Agterm{Bin: "agtermctl", Run: w.agterm.run, Anchor: "s-c"}
	w.agterm.calls = nil
	for _, o := range Apply(context.Background(), &p, steps, Deps{Launcher: ag, Lister: ag, Closer: ag, Exe: "/opt/qm/bin/qm", Now: func() time.Time { return now }}) {
		if o.Err != nil {
			t.Fatalf("%s: %v", o.Step.Name, o.Err)
		}
	}
	typed := slices.ContainsFunc(w.agterm.calls, func(c string) bool { return strings.HasPrefix(c, "session type --target s-h ") })
	if !typed || slices.Contains(w.agterm.verbs(), "session new") || p.Sessions[adHand].ID != "s-h" {
		t.Fatalf("w-hand not resumed in its own tab: %q, ref %+v", w.agterm.calls, p.Sessions[adHand])
	}
	w.noTabMoved(t)

	// qm down closes every tab, wherever it is.
	w.procs = append(w.procs, hand)
	w.agterm.idle = nil
	for _, s := range steps {
		if s.Name == "w-hand" {
			w.agterm.fg["s-h"] = []string{"claude", "-n", "w-hand", "--resume", s.SessionID}
		}
	}
	if cands, err = Gather(&p, recs, Env{Now: now, Live: w.live(t), TranscriptPath: w.transcriptPath, Trusted: trusted}); err != nil {
		t.Fatal(err)
	}
	for _, o := range Down(context.Background(), &p, Plan(cands, false, now), agtermTerms{ag}, false) {
		if o.Err != nil {
			t.Fatalf("down %s: %v", o.Step.Name, o.Err)
		}
	}
	for _, tab := range []string{"s-c", "s-q", "s-h"} {
		if !w.agterm.has("session close --target " + tab + " --json") {
			t.Fatalf("%s not closed: %q", tab, w.agterm.calls)
		}
	}
}

// A split tab is recorded, with a note: qm down never closes it while it is
// split (closable), so the note says it is left open.
func TestAdoptSplitTabNoted(t *testing.T) {
	w := newAdoptWorld(t)
	w.agterm.split = map[string]bool{"s-h": true}
	ap := w.adopt(t, allThree)
	if ap.Project.Sessions[adHand].ID != "s-h" || !notesHold(ap.Notes, "w-hand: its agterm tab s-h is split or has companion sessions") {
		t.Fatalf("ref %+v, notes %q", ap.Project.Sessions[adHand], ap.Notes)
	}
}
