package up

// What a project's sessions left on disk (Disk.Report), for qm disk. It is a
// report: nothing here removes or writes anything, and git runs through
// ExecRead. Whether a worktree is done is what qm finish's proof says of it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/launch"
	"github.com/IZZY-Agency/quartermaster/internal/plain"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
)

const (
	// diskStepTimeout bounds the git, gh and process calls about one worktree
	// or repository.
	diskStepTimeout = 2 * time.Minute
	// diskWorkers is how many folders are looked at at a time.
	diskWorkers = 8
	// largestShown is how many of the scratchpad folders with no record are
	// listed.
	largestShown = 5
	// goneShown is how many of the projects whose folder is gone are named.
	goneShown = 5
	// oldReviewDays is the age in days from which review folders are counted apart.
	oldReviewDays = 30
	// maxJobFile bounds what is read of a review's job file.
	maxJobFile = 4 << 20
)

// Disk is what the report is made from. Records is the decision log as qm up
// reads it, Run runs git and gh and must not write (ExecRead). Recorded and
// Sessions read the scratchpad records, Live lists the running sessions (as in
// Scratch). All says Projects is every project qm knows, so what qm keeps for
// none of them is shown too.
type Disk struct {
	Projects []Project
	All      bool
	Records  []route.Record
	Run      DirRunner
	Procs    func(ctx context.Context) ([]ProcCwd, error)
	Live     func() (map[string]bool, error)
	Recorded func(sid string) (string, error)
	Sessions func() ([]string, error)

	// FinishRoot is the folder of the project qm finish acts in, "" for none,
	// and Finish the worker each qm finish NAME there takes, by the resolved
	// folder it would clean up. ByVariable says QM_PROJECT_ID is set, whether
	// or not it names a project.
	FinishRoot string
	Finish     map[string]Candidate
	ByVariable bool

	ReviewsDir string
	HandoffDir string

	// Temps, when set, takes the place of the temporary folders Claude Code's
	// folder of this user is looked for in (scratchTemps), for the count of
	// the scratchpads with no record.
	Temps func() []string

	Now time.Time
	// Measuring, when set, is told what is measured next.
	Measuring func(what string)
}

// DiskItem is one line of the report. Part: it is in the item above already,
// and counts in no total.
type DiskItem struct {
	Name string
	Usage
	Why  string
	Part bool
}

// DiskGroup is one part of the report, its items largest first.
type DiskGroup struct {
	Title string
	Items []DiskItem
	Notes []string
}

// Total is what the group's items take.
func (g DiskGroup) Total() (all Usage) {
	for _, it := range g.Items {
		if !it.Part {
			all = all.Plus(it.Usage)
		}
	}
	return all
}

// diskLook is one report being made: Disk with the projects whose folder is
// there, and what each group shows, found before anything is measured.
type diskLook struct {
	Disk
	gone    []Project
	workers WorkerIndex
	repos   []diskRepo
	notes   []string // about the repositories
	extra   []extraWorktree
	pads    padRecords
	// unrecorded are the scratchpad folders no record names.
	unrecorded []string
	reviewed   reviewFolders
	handed     handoffFolders
	// apart are the folders with a line of their own in this report: measured
	// there, and left out of the size of a folder they are in.
	apart map[string]bool
}

// claim gives the folder dir, a resolved path, to the group that asks first.
func (l *diskLook) claim(dir string) bool {
	if l.apart[dir] {
		return false
	}
	l.apart[dir] = true
	return true
}

// look starts a report: the projects whose folder is there, and the others.
func (d Disk) look() *diskLook {
	l := &diskLook{Disk: d, workers: IndexWorkers(d.Records), apart: map[string]bool{}}
	l.Projects = nil
	for _, p := range d.Projects {
		if isDir(p.Root) {
			l.Projects = append(l.Projects, p)
		} else {
			l.gone = append(l.gone, p)
		}
	}
	return l
}

// Report makes the report. ready gets each group as soon as it is measured.
func (d Disk) Report(ctx context.Context, ready func(DiskGroup)) {
	l := d.look()
	l.findRepos(ctx)
	// The worktrees first: one that is a scratchpad too is a worktree.
	l.findWorktrees()
	l.readPads()
	l.findUnrecorded()
	l.findReviews()
	l.findHandoffs()
	for _, step := range []struct {
		what  string
		group func() DiskGroup
	}{
		{"the projects", l.goneProjects},
		{"the worktrees", func() DiskGroup { return l.worktrees(ctx) }},
		{"the worktree entries whose folder is gone", func() DiskGroup { return l.goneEntries(ctx) }},
		{"the recorded scratchpads", l.scratchpads},
		{"the other scratchpad folders", l.others},
		{"the review folders", l.reviews},
		{"the handoff notes", l.handoffs},
	} {
		if d.Measuring != nil {
			d.Measuring(step.what)
		}
		ready(step.group())
	}
}

// inParallel is f of each of in, in its order, diskWorkers at a time.
func inParallel[T, R any](in []T, f func(T) R) []R {
	out := make([]R, len(in))
	slots := make(chan struct{}, diskWorkers)
	var wg sync.WaitGroup
	for i := range in {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			out[i] = f(in[i])
		})
	}
	wg.Wait()
	return out
}

func largestFirst(items []DiskItem) {
	slices.SortStableFunc(items, func(a, b DiskItem) int {
		switch {
		case a.Size != b.Size:
			return int(max(-1, min(1, b.Size-a.Size)))
		default:
			return strings.Compare(a.Name, b.Name)
		}
	})
}

// workersOf is the worker Records tied to p, those of its reserved sessions
// included.
func (l *diskLook) workersOf(p Project) []route.Record {
	return append(l.workers.Of(p), slices.Collect(maps.Values(p.Starting))...)
}

// goneProjects is the group of the projects whose folder is not there: their
// workers are not looked at, since nothing shows what became of the project.
func (l *diskLook) goneProjects() DiskGroup {
	g := DiskGroup{Title: fmt.Sprintf("%d project(s) whose folder is gone", len(l.gone))}
	for i, p := range l.gone {
		if i == goneShown {
			g.Notes = append(g.Notes, fmt.Sprintf("and %d more", len(l.gone)-i))
			break
		}
		g.Items = append(g.Items, DiskItem{Name: p.Root, Why: "moved, deleted, or on a disk that is not there: the worktrees of its workers are not looked at"})
	}
	return g
}

// diskRepo is one repository of the projects: its main checkout, its
// worktrees, the main checkout first, and the folders of the projects it was
// found through.
type diskRepo struct {
	main     string
	wts      []worktree
	projects []string
}

// lists says whether git worktree list names the folder dir.
func (r diskRepo) lists(dir string) bool {
	return slices.ContainsFunc(r.wts, func(w worktree) bool { return realPath(w.Path) == dir })
}

// recordedDir is a folder of project: its own, a worker's, or with worktree
// the root of a worktree made for a worker.
type recordedDir struct {
	dir, project string
	worktree     bool
	// common is the git folder all worktrees of its repository share, and top
	// the worktree it lies in.
	common, top string
	err         error
}

// findRepos finds the repositories of the projects' folders and of their
// workers' recorded folders. One is looked at when its own list of worktrees
// holds the recorded worktree, or the worktree the folder lies in; a folder
// that is gone names none. A folder in no repository is not spoken of.
func (l *diskLook) findRepos(ctx context.Context) {
	var dirs []recordedDir
	seen := map[recordedDir]bool{}
	add := func(d recordedDir) {
		if !seen[d] && isDir(d.dir) && inRepo(d.dir) {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	for _, p := range l.Projects {
		add(recordedDir{dir: p.Root, project: p.Root})
		for _, r := range l.workersOf(p) {
			add(recordedDir{dir: r.Cwd, project: p.Root})
			add(recordedDir{dir: r.Worktree, project: p.Root, worktree: true})
		}
	}
	dirs = inParallel(dirs, func(d recordedDir) recordedDir { return l.locate(ctx, d) })
	var commons []string
	of := map[string][]recordedDir{}
	for _, d := range dirs {
		if d.err != nil {
			l.notes = append(l.notes, fmt.Sprintf("the repository of %s was not found: %v", d.dir, d.err))
			continue
		}
		if len(of[d.common]) == 0 {
			commons = append(commons, d.common)
		}
		of[d.common] = append(of[d.common], d)
	}
	type listed struct {
		diskRepo
		err error
	}
	for i, f := range inParallel(commons, func(common string) (f listed) {
		ctx, cancel := context.WithTimeout(ctx, diskStepTimeout)
		defer cancel()
		f.wts, f.err = worktrees(ctx, l.Run, of[common][0].dir)
		return f
	}) {
		if f.err != nil {
			l.notes = append(l.notes, fmt.Sprintf("the worktrees of %s were not listed: %v", commons[i], f.err))
			continue
		}
		for _, d := range of[commons[i]] {
			at := d.top
			if d.worktree {
				at = realPath(d.dir)
			}
			if !f.lists(at) {
				l.notes = append(l.notes, fmt.Sprintf("%s is no worktree its repository lists: not looked at", d.dir))
			} else if !slices.Contains(f.projects, d.project) {
				f.projects = append(f.projects, d.project)
			}
		}
		if len(f.projects) > 0 {
			f.main = f.wts[0].Path
			l.repos = append(l.repos, f.diskRepo)
		}
	}
}

// locate fills in the repository of d.
func (l *diskLook) locate(ctx context.Context, d recordedDir) recordedDir {
	ctx, cancel := context.WithTimeout(ctx, diskStepTimeout)
	defer cancel()
	out, err := l.Run(ctx, d.dir, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if common := gitLine(out); err == nil && filepath.IsAbs(common) {
		d.common = realPath(common)
	} else {
		d.err = errors.Join(err, errors.New("git names no folder of it"))
		return d
	}
	// A bare repository has no worktree there, and is in its list itself.
	d.top = realPath(d.dir)
	if out, err := l.Run(ctx, d.dir, "git", "rev-parse", "--show-toplevel"); err == nil {
		d.top = realPath(gitLine(out))
	}
	return d
}

// inRepo says whether dir or a folder above it holds a .git.
func inRepo(dir string) bool {
	for d := realPath(dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}

// entryGone says whether w is an entry git would prune with no folder there:
// git marks one too when only the .git file in the folder is missing.
func entryGone(w worktree) bool {
	_, err := os.Lstat(w.Path)
	return w.Prunable && errors.Is(err, fs.ErrNotExist)
}

// newestByName is the newest of recs of each worker name.
func newestByName(recs []route.Record) map[string]route.Record {
	out := map[string]route.Record{}
	for _, r := range recs {
		if was, ok := out[r.Name]; r.Name != "" && (!ok || !r.Time.Before(was.Time)) {
			out[r.Name] = r
		}
	}
	return out
}

// extraWorktree is a worktree of repo other than its main checkout.
type extraWorktree struct {
	repo diskRepo
	worktree
}

// findWorktrees finds the extra worktrees whose folder is there, or whose
// entry git would not prune.
func (l *diskLook) findWorktrees() {
	for _, r := range l.repos {
		for _, w := range r.wts[1:] {
			if !entryGone(w) && l.claim(realPath(w.Path)) {
				l.extra = append(l.extra, extraWorktree{r, w})
			}
		}
	}
}

// worktrees is the group of the extra worktrees.
func (l *diskLook) worktrees(ctx context.Context) DiskGroup {
	// The processes' folders are read once for the report.
	procs := sync.OnceValues(func() ([]ProcCwd, error) {
		ctx, cancel := context.WithTimeout(ctx, diskStepTimeout)
		defer cancel()
		return l.Procs(ctx)
	})
	fin := Finisher{Run: l.Run, Procs: func(context.Context) ([]ProcCwd, error) { return procs() }, DryRun: true}
	elsewhere := l.workersElsewhere()
	items := inParallel(l.extra, func(w extraWorktree) DiskItem {
		return l.worktree(ctx, fin, elsewhere, w)
	})
	largestFirst(items)
	return DiskGroup{Title: fmt.Sprintf("%d extra worktree(s) in %d repository(ies)", len(items), len(l.repos)), Items: items, Notes: l.notes}
}

// workersElsewhere are the folders recorded for workers of the projects
// qm finish does not act in, each with its project's folder.
func (l *diskLook) workersElsewhere() map[string]string {
	out := map[string]string{}
	for _, p := range l.Projects {
		if p.Root == l.FinishRoot {
			continue
		}
		for _, r := range l.workersOf(p) {
			dir := r.Cwd
			if r.Worktree != "" {
				dir = r.Worktree
			}
			out[realPath(dir)] = p.Root
		}
	}
	return out
}

// removes says which command removes worktree w, when it is merged and clean:
// qm finish NAME when that takes this very folder, else git's. Of a project
// qm finish does not act in, the report made there says it.
func (l *diskLook) removes(w extraWorktree, elsewhere map[string]string) string {
	// The line would show another path than the one the command is for.
	if !showable(w.Path) || !showable(w.repo.main) {
		return "the path has characters that cannot be shown safely"
	}
	if c, ok := l.Finish[realPath(w.Path)]; ok {
		return "`qm finish " + launch.Quote(c.Name) + "` removes it"
	}
	at := elsewhere[realPath(w.Path)]
	if at == "" && l.All && !slices.Contains(w.repo.projects, l.FinishRoot) {
		at = w.repo.projects[0]
	}
	if at == "" {
		return "`git -C " + launch.Quote(w.repo.main) + " worktree remove " + launch.Quote(w.Path) + "` removes it"
	}
	if l.ByVariable {
		at += ", without QM_PROJECT_ID,"
	}
	return "`qm disk` in " + at + " names the command"
}

// showable says whether a command with path reads as it runs: the line printer
// keeps every character of it, none ends the backticks around the command, and
// none means something else to a shell inside single quotes (fish reads a
// backslash there).
func showable(path string) bool {
	return plain.Line(path) == path && !strings.ContainsAny(path, "`\\")
}

// worktree is the line of worktree w: merged and clean, with the command that
// removes it, or why not. A lock is what the proof says of it, and the listed
// one where the proof stopped before it looked.
func (l *diskLook) worktree(ctx context.Context, fin Finisher, elsewhere map[string]string, w extraWorktree) DiskItem {
	it := DiskItem{Name: w.Path}
	unlooked := func(why string) DiskItem {
		it.Why = why
		if lock := w.lockedWhy(); lock != "" {
			it.Why += "; " + lock
		}
		return it
	}
	if !isDir(w.Path) {
		return unlooked("its folder is not there, or cannot be looked at")
	}
	it.Usage = measure(w.Path, l.apart).Usage
	if w.Prunable {
		return unlooked("git calls it prunable, but its folder is there: `git worktree prune` would forget it")
	}
	ctx, cancel := context.WithTimeout(ctx, diskStepTimeout)
	defer cancel()
	if w.Branch == "" {
		return unlooked("it is on no branch (detached)" + l.unmerged(ctx, w.Path, "", true))
	}
	who, picked := l.Finish[realPath(w.Path)]
	if !picked {
		who = Candidate{Cwd: w.Path}
	}
	pr, err := ProveMerged(ctx, l.Run, who, l.FinishRoot)
	if err != nil {
		return unlooked(err.Error() + l.unmerged(ctx, w.Path, pr.Default, true))
	}
	res, removes := fin.RemoveWorktree(ctx, pr, pr.Folder, false)
	if removes == "" {
		_, why, _ := strings.Cut(res.Line, ": left: ")
		why += "; " + pr.String() + l.unmerged(ctx, w.Path, pr.Default, false)
		if res.beforeLock {
			return unlooked(why)
		}
		it.Why = why
		return it
	}
	it.Why = fmt.Sprintf("merged and clean (pull request #%d, %s): %s", pr.Number, pr.URL, l.removes(w, elsewhere))
	if _, ignored, ok := strings.Cut(res.Line, "no process in it; "); ok {
		it.Why += "; " + ignored
	}
	return it
}

// unmerged says what of the worktree at path is not on the default branch:
// its commits and, with files, its uncommitted files; "" for none of them.
func (l *diskLook) unmerged(ctx context.Context, path, def string, files bool) string {
	out := ""
	if files {
		status, err := l.Run(ctx, path, "git", "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
		if n := strings.Count(string(status), "\x00"); err != nil {
			out += "; its status was not read"
		} else if n > 0 {
			out += fmt.Sprintf("; %d uncommitted or untracked file(s)", n)
		}
	}
	if def == "" {
		if def = defaultBranch(ctx, l.Run, path); def == "" {
			return out
		}
	}
	args := []string{"rev-list", "--count", "HEAD", "--not"}
	for _, ref := range []string{"refs/heads/" + def, "refs/remotes/origin/" + def} {
		if _, err := l.Run(ctx, path, "git", "rev-parse", "--verify", "--quiet", ref); err == nil {
			args = append(args, ref)
		}
	}
	count, err := l.Run(ctx, path, "git", args...)
	if n := gitLine(count); err != nil {
		out += "; its commits were not counted"
	} else if n != "0" {
		out += fmt.Sprintf("; %s commit(s) not on %s", n, def)
	}
	return out
}

// prune is what a prune in repository r would do.
func (l *diskLook) prune(ctx context.Context, r diskRepo) GonePrune {
	ctx, cancel := context.WithTimeout(ctx, diskStepTimeout)
	defer cancel()
	return pruneOf(ctx, l.Run, r.wts)
}

// goneEntries is the group of the worktree entries whose folder is gone, one
// line per repository: git worktree prune takes all of a repository's.
func (l *diskLook) goneEntries(ctx context.Context) DiskGroup {
	var items []DiskItem
	n := 0
	for _, r := range l.repos {
		p := l.prune(ctx, r)
		if len(p.Entries) == 0 {
			continue
		}
		n += len(p.Entries)
		it := DiskItem{Name: p.Main + ": " + p.Entries.String(), Why: p.Why}
		if it.Why == "" {
			command := "qm clean --yes"
			// qm clean without --all looks at FinishRoot's repositories only.
			if l.All && !slices.Contains(r.projects, l.FinishRoot) {
				command = "qm clean --all --yes"
			}
			it.Why = "`" + command + "` prunes them"
		}
		items = append(items, it)
	}
	return DiskGroup{Title: fmt.Sprintf("%d worktree entry(ies) whose folder is gone", n), Items: items}
}

// padRecords is what the scratchpad records say, each read once.
type padRecords struct {
	sids  map[string][]string // the sessions of each folder, by its resolved path
	dirs  []string            // the folders that are shown
	why   map[string]string   // the state of each session
	bad   []DiskItem          // what is not to be measured, and why
	notes []string
	err   error // the records were not listed
}

// readPads reads the records of the scratchpads. Those of the projects'
// sessions are shown, with All every one; one that is gone or empty is not.
func (l *diskLook) readPads() {
	l.pads.sids, l.pads.why = map[string][]string{}, l.padStates()
	sids, err := l.Sessions()
	if err != nil {
		l.pads.err = err
		return
	}
	for _, sid := range sids {
		dir, err := l.Recorded(sid)
		_, ours := l.pads.why[sid]
		ours = ours || l.All
		switch {
		case err != nil && ours:
			l.pads.bad = append(l.pads.bad, DiskItem{Name: "scratchpad of session " + sid, Why: "its record was not read: " + err.Error()})
		case err != nil || dir == "":
		default:
			real, why := scratchReal(dir, sid)
			if why == "" {
				l.pads.sids[real] = append(l.pads.sids[real], sid)
			} else if ours && !gone(dir) {
				l.pads.bad = append(l.pads.bad, DiskItem{Name: dir, Why: "not measured: " + why})
			}
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(l.pads.sids)) {
		shown := l.All || slices.ContainsFunc(l.pads.sids[dir], func(sid string) bool { return l.pads.why[sid] != "" })
		entries, err := os.ReadDir(dir)
		if empty := errors.Is(err, fs.ErrNotExist) || err == nil && len(entries) == 0; shown && !empty && l.claim(dir) {
			l.pads.dirs = append(l.pads.dirs, dir)
		}
	}
}

// scratchReal is the resolved path of the scratchpad dir recorded for session
// sid, or why it is not one to walk: another shape, or a link in it.
func scratchReal(dir, sid string) (real, why string) {
	at, err := scratchShape(dir, sid)
	if err != nil {
		return "", err.Error()
	}
	real = filepath.Join(at.base, at.dir, scratchName)
	if realPath(real) != real {
		return "", "a folder in its path is a link"
	}
	return real, ""
}

// padStates says of each session of the projects' workers what becomes of its
// scratchpad.
func (l *diskLook) padStates() map[string]string {
	const finished = "emptied when the worker is finished with `qm up done` or `qm finish`, unless it holds a repository or another session shares it"
	live, err := l.Live()
	if err != nil {
		l.pads.notes = append(l.pads.notes, "the running sessions were not read: "+err.Error())
	}
	out := map[string]string{}
	add := func(sid, why string) {
		if was := out[sid]; was != "" && was != why { // two projects record it
			why = was + "; " + why
		}
		out[sid] = why
	}
	for _, p := range l.gone {
		of := map[string]bool{}
		for _, r := range l.workersOf(p) {
			of[r.ClaudeSession] = true
		}
		for sid := range p.Done {
			of[sid] = true
		}
		for sid := range p.Adopted {
			of[sid] = true
		}
		for sid := range of {
			add(sid, fmt.Sprintf("session %s of project %s, whose folder is gone", sid, p.ID))
		}
	}
	for _, p := range l.Projects {
		recs := l.workersOf(p)
		names := map[string]string{}
		for sid := range p.Done {
			names[sid] = sid
		}
		for sid, a := range p.Adopted {
			names[sid] = a.Name
		}
		for sid, r := range newestWorkers(&p, recs) {
			names[sid] = r.Name
		}
		newest := newestByName(recs)
		for sid, name := range names {
			runs := ""
			if live[sid] {
				runs = " runs"
			}
			_, done := p.Done[sid]
			switch last, ok := newest[name]; {
			case done && runs == "":
				add(sid, "worker "+name+" is marked done, and this was not emptied then")
			case done:
				add(sid, "worker "+name+" is marked done, and still runs")
			case ok && last.ClaudeSession != sid:
				add(sid, "an earlier session of worker "+name+runs+": `qm up done` and `qm finish` empty the newest one's")
			default:
				add(sid, "worker "+name+runs+": "+finished)
			}
		}
	}
	return out
}

// scratchpads is the group of the recorded scratchpads.
func (l *diskLook) scratchpads() DiskGroup {
	g := DiskGroup{Items: slices.Clone(l.pads.bad)}
	items, notes := l.measured(l.pads.dirs, func(dir string) string {
		var why []string
		for _, sid := range l.pads.sids[dir] {
			if w := l.pads.why[sid]; w != "" {
				why = append(why, w)
			} else {
				why = append(why, "session "+sid+" is of no project looked at")
			}
		}
		return strings.Join(slices.Compact(why), "; ")
	})
	g.Items = append(g.Items, items...)
	largestFirst(g.Items)
	g.Title = fmt.Sprintf("%d recorded scratchpad(s)", len(g.Items))
	g.Notes = slices.Concat(notes, l.pads.notes)
	if l.pads.err != nil {
		g.Notes = append(g.Notes, "the scratchpad records were not read: "+l.pads.err.Error())
	}
	return g
}

// measured are the lines of the folders dirs, and a note about the folders
// inside them that have their own.
func (l *diskLook) measured(dirs []string, why func(dir string) string) (items []DiskItem, notes []string) {
	skipped := 0
	for i, w := range inParallel(dirs, func(dir string) walked { return measure(dir, l.apart) }) {
		items = append(items, DiskItem{Name: dirs[i], Usage: w.Usage, Why: why(dirs[i])})
		skipped += w.skipped
	}
	if skipped > 0 {
		notes = []string{fmt.Sprintf("%d folder(s) inside them have a line of their own, and count there", skipped)}
	}
	return items, notes
}

// findUnrecorded finds the scratchpad folders in Claude Code's temporary
// folder that no record of qm names. When the records were not listed, none is
// known to have no record.
func (l *diskLook) findUnrecorded() {
	if l.pads.err != nil {
		return
	}
	for _, base := range l.claudeTemps() {
		pads, _ := filepath.Glob(filepath.Join(globQuote(base), "*", "*", scratchName)) // the pattern is sound
		for _, pad := range pads {
			// A link leads to what is counted elsewhere, or is no scratchpad.
			info, err := os.Lstat(pad)
			if _, recorded := l.pads.sids[pad]; err == nil && info.IsDir() && realPath(pad) == pad && !recorded && l.claim(pad) {
				l.unrecorded = append(l.unrecorded, pad)
			}
		}
	}
}

// others is the group of the unrecorded scratchpad folders: their sum, and the
// largest.
func (l *diskLook) others() DiskGroup {
	g := DiskGroup{Title: "scratchpad folders qm has no record of"}
	if len(l.unrecorded) == 0 {
		return g
	}
	items, notes := l.measured(l.unrecorded, func(string) string { return "no record of qm names it" })
	g.Notes = notes
	largestFirst(items)
	sum := DiskItem{Name: fmt.Sprintf("%d folder(s), the largest below", len(items)),
		Why: "of every project; `cleanupPeriodDays` in Claude Code's settings is what bounds them"}
	for i := range items {
		items[i].Part = true
		sum.Usage = sum.Plus(items[i].Usage)
	}
	g.Items = append([]DiskItem{sum}, items[:min(len(items), largestShown)]...)
	return g
}

// claudeTemps are this user's claude-<uid> folders, resolved, each once.
func (l *diskLook) claudeTemps() (out []string) {
	temps := l.Temps
	if temps == nil {
		temps = scratchTemps
	}
	for _, tmp := range temps() {
		base := filepath.Join(realPath(tmp), "claude-"+strconv.Itoa(scratchUID()))
		if info, err := os.Lstat(base); err == nil && ownFolder(info) == nil && !slices.Contains(out, base) {
			out = append(out, base)
		}
	}
	return out
}

// globQuote is path with filepath.Glob's special characters escaped.
func globQuote(path string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(path)
}

// reviewJob is what the report reads of a review's job file.
type reviewJob struct {
	Repo      string `json:"repo"`
	UpProject string `json:"up_project"`
}

// readJob reads the job file of the review folder dir: a regular file of at
// most maxJobFile bytes, not a link, and never waited for.
func readJob(dir string) (job reviewJob, err error) {
	f, err := os.OpenFile(filepath.Join(dir, "job.json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return job, err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return job, errors.Join(err, errors.New("no regular file"))
	}
	b, err := io.ReadAll(io.LimitReader(f, maxJobFile+1))
	if err != nil {
		return job, err
	}
	if len(b) > maxJobFile {
		return job, errors.New("too large")
	}
	return job, json.Unmarshal(b, &job)
}

// ofProjects says whether job is of the projects: it names one, or a
// repository of theirs or a folder in one, which may be a worktree that is
// gone.
func (l *diskLook) ofProjects(job reviewJob) bool {
	if job.UpProject != "" {
		return slices.ContainsFunc(l.Projects, func(p Project) bool { return p.ID == job.UpProject })
	}
	return filepath.IsAbs(job.Repo) && slices.ContainsFunc(l.repos, func(r diskRepo) bool { return heldFolder(r.wts, job.Repo) || realPath(job.Repo) == realPath(r.main) })
}

// reviewFolders are the review folders that are shown, and how many are not.
type reviewFolders struct {
	dirs                    []string
	elsewhere, unread, none int
	notes                   []string
}

// findReviews finds the review folders of the projects, or with All every
// one.
func (l *diskLook) findReviews() {
	v := &l.reviewed
	entries, err := os.ReadDir(l.ReviewsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		v.notes = append(v.notes, "not every review folder was read: "+err.Error())
	}
	type owner struct{ ours, unread bool }
	owners := inParallel(entries, func(e fs.DirEntry) owner {
		if l.All || !isReview(e) {
			return owner{ours: true}
		}
		job, err := readJob(filepath.Join(l.ReviewsDir, e.Name()))
		return owner{err == nil && l.ofProjects(job), err != nil}
	})
	for i, e := range entries {
		dir := filepath.Join(realPath(l.ReviewsDir), e.Name())
		switch {
		case !isReview(e):
			v.none++
		case owners[i].unread:
			v.unread++
		case !owners[i].ours:
			v.elsewhere++
		case l.claim(dir):
			v.dirs = append(v.dirs, dir)
		}
	}
}

func isReview(e fs.DirEntry) bool { return e.IsDir() && spawn.IsReviewID(e.Name()) }

// reviews is the group of qm's review folders: their sum, and how much of it
// is older than oldReviewDays.
func (l *diskLook) reviews() DiskGroup {
	v := l.reviewed
	g := DiskGroup{Title: "review folders", Notes: v.notes}
	cutoff := l.Now.AddDate(0, 0, -oldReviewDays)
	var all, old Usage
	olds := 0
	items, notes := l.measured(v.dirs, func(string) string { return "" })
	for _, it := range items {
		all = all.Plus(it.Usage)
		if it.Written.Before(cutoff) {
			olds++
			old = old.Plus(it.Usage)
		}
	}
	g.Notes = append(g.Notes, notes...)
	if len(items) > 0 {
		g.Items = append(g.Items, DiskItem{Name: fmt.Sprintf("%d folder(s)", len(items)), Usage: all, Why: "in " + l.ReviewsDir + "; `qm clean` removes old ones that have ended"},
			DiskItem{Name: fmt.Sprintf("%d of them last written more than %d days ago", olds, oldReviewDays), Usage: old, Why: "in the size above", Part: true})
	}
	if v.elsewhere > 0 {
		g.Notes = append(g.Notes, fmt.Sprintf("%d more are of other projects, or of none: --all counts them too", v.elsewhere))
	}
	if v.unread > 0 {
		g.Notes = append(g.Notes, fmt.Sprintf("%d more have a job.json that was not read, so whose they are is not known: --all counts them too", v.unread))
	}
	if v.none > 0 && l.All {
		g.Notes = append(g.Notes, fmt.Sprintf("%d other entries of %s are no review folders", v.none, l.ReviewsDir))
	}
	return g
}

// handoffFolders are the folders of handoff notes that are shown, one per
// project, and with All the files beside them.
type handoffFolders struct {
	dirs, loose, notes []string
	// links are the entries that are links: each counts as the link itself,
	// and is not walked.
	links []string
}

func (l *diskLook) findHandoffs() {
	h := &l.handed
	root := realPath(l.HandoffDir)
	if !l.All {
		for _, p := range l.Projects {
			dir := filepath.Join(root, p.ID)
			switch info, err := os.Lstat(dir); {
			case err != nil:
			case info.Mode()&fs.ModeSymlink != 0:
				h.links = append(h.links, dir)
			case info.IsDir() && l.claim(dir):
				h.dirs = append(h.dirs, dir)
			}
		}
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.notes = append(h.notes, "not every handoff folder was read: "+err.Error())
	}
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			h.links = append(h.links, dir)
		case !e.IsDir():
			h.loose = append(h.loose, dir)
		case l.claim(dir):
			h.dirs = append(h.dirs, dir)
		}
	}
}

// handoffs is the group of the handoff notes.
func (l *diskLook) handoffs() DiskGroup {
	const why = "handoff notes and briefs; qm removes none"
	h := l.handed
	g := DiskGroup{Title: "handoff notes", Notes: h.notes}
	if len(h.loose) > 0 {
		it := DiskItem{Name: fmt.Sprintf("%d file(s) in %s, of no project", len(h.loose), l.HandoffDir), Why: why}
		for _, file := range h.loose {
			it.Usage = it.Plus(measure(file, nil).Usage)
		}
		g.Items = append(g.Items, it)
	}
	for _, link := range h.links {
		it := DiskItem{Name: link, Why: why + "; a link, not followed"}
		if info, err := os.Lstat(link); err == nil {
			var t tally
			t.add(info)
			it.Usage = t.Usage
		} else {
			it.Partial = true
		}
		g.Items = append(g.Items, it)
	}
	items, notes := l.measured(h.dirs, func(dir string) string {
		if slices.ContainsFunc(l.gone, func(p Project) bool { return p.ID == filepath.Base(dir) }) {
			return why + "; its project's folder is gone"
		}
		return why
	})
	g.Items = append(g.Items, items...)
	g.Notes = append(g.Notes, notes...)
	largestFirst(g.Items)
	return g
}
