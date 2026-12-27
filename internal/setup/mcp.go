package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/IZZY-Agency/quartermaster/internal/claudecode"
	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/paths"
	"github.com/IZZY-Agency/quartermaster/internal/plain"
)

// MCPAddRequest is qm mcp add: the entry's name, exactly one source (URL, a
// remote HTTP server qm writes a file for; File, a .mcp.json kept where it
// is; FromClaude, a server of the user's Claude Code config qm copies to a
// file; Connector, an account connector's address) and its patterns.
type MCPAddRequest struct {
	Name                             string
	URL, File, FromClaude, Connector string
	Match                            []string
}

// ErrUsage marks a qm mcp error in how the command was called (a bad name,
// no source or two, an address that is not one): qm mcp exits 2 on it.
var ErrUsage = errors.New("usage")

// MCPDir is the folder of the server files qm writes: <config dir>/mcp.
func MCPDir() (string, error) {
	p, err := config.Path()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "mcp"), nil
}

// ownFile is the file qm writes for the entry name; qm mcp remove deletes
// an entry's file only when it is this one.
func ownFile(name string) (string, error) {
	dir, err := MCPDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

// usagef is an ErrUsage error: how qm mcp was called is wrong.
func usagef(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrUsage}, a...)...)
}

// MCPAdd adds an entry to the config's mcp catalogue. A server file qm
// writes goes to MCPDir, mode 0600, as a definition may hold a header with
// a secret; it is created there exclusively, and removed again only when
// this call made it and could not write the config. The config is written as
// qm init writes it (the whole JSON, keys qm does not know kept), after a
// backup of the file it replaces, under a lock so that two qm mcp commands
// at once do not lose each other's change. Nothing from a server definition
// is printed, and no address with its user or query part.
func MCPAdd(r MCPAddRequest, out io.Writer) error {
	if !config.ValidMCPName(r.Name) {
		return usagef("%s: the name must be lower-case letters, digits and hyphens, starting with a letter or a digit, at most 64", ShownArg(r.Name))
	}
	n := 0
	for _, s := range []string{r.URL, r.File, r.FromClaude, r.Connector} {
		if s != "" {
			n++
		}
	}
	if n != 1 {
		return usagef("give one of --url, --file, --from-claude or --connector")
	}
	entry := config.MCPServer{Connector: r.Connector, Match: r.Match}
	switch {
	case r.URL != "":
		if err := checkURL(r.URL); err != nil {
			return err
		}
		// The server is written under the entry's name.
		if err := config.CheckMCPName(r.Name); err != nil {
			return usagef("%s: %s", r.Name, err)
		}
	case r.Connector != "":
		if err := config.CheckConnector(r.Connector); err != nil {
			return usagef("--connector: %s", hideAddress(err.Error(), r.Connector))
		}
	}
	// The entry's own rules (its patterns) are checked before anything is
	// read or written; the file's path is a stand-in until it is known.
	probe := entry
	if probe.Connector == "" {
		probe.Config = string(filepath.Separator)
	}
	if err := probe.Check(); err != nil {
		return usagef("%s: %s", r.Name, hideAddress(err.Error(), r.Connector))
	}

	if err := addLocked(r, entry, out); err != nil {
		return err
	}
	// The hint reads Claude Code's state, which qm does not change: after
	// the lock is released, so a slow read holds no other qm mcp command.
	if r.URL != "" {
		if other := claudeServerAt(r.URL); other != "" && other != r.Name {
			say(out, "Note: your Claude Code config has %s as server %s, and Claude Code finds a stored login by the server's name, so a worker would have to log in to %s again; qm mcp remove %s, then qm mcp add %s --from-claude %s reuses that login.\n",
				redactAddress(r.URL), plain.Line(other), r.Name, r.Name, r.Name, plain.Line(other))
		}
	}
	return nil
}

// addLocked is MCPAdd's change of the config, under its lock: entry, the
// checked request r, written with its server file.
func addLocked(r MCPAddRequest, entry config.MCPServer, out io.Writer) error {
	cfgPath, err := config.Path()
	if err != nil {
		return err
	}
	unlock, err := lockConfig(cfgPath)
	if err != nil {
		return err
	}
	defer unlock()
	m, existed, err := readConfigMap(cfgPath)
	if err != nil {
		return err
	}
	cat, err := catalogue(m)
	if err != nil {
		return err
	}
	if _, ok := cat[r.Name]; ok {
		return fmt.Errorf("%s is in the catalogue already: qm mcp remove %s first", r.Name, r.Name)
	}

	var data []byte // the server file qm writes, nil for none
	switch {
	case r.URL != "":
		data, err = serverFile(r.Name, map[string]string{"type": "http", "url": r.URL})
	case r.FromClaude != "":
		data, err = fromClaude(r.FromClaude)
	case r.File != "":
		entry.Config, err = userFile(r.File)
	}
	if err != nil {
		return err
	}
	rollback := func() {}
	if data == nil {
		// No file to write, but an interrupted remove of the name is
		// finished all the same.
		if f, err := openMCPFolder(false); err == nil {
			if f.finishRemove(r.Name) {
				say(out, "Deleted %s, the file an interrupted qm mcp remove %s left\n", f.at(stagedName(r.Name)), r.Name)
			}
			f.close()
		}
	}
	if data != nil {
		f, err := openMCPFolder(true)
		if err != nil {
			return err
		}
		defer f.close()
		if err := f.root.Chmod(".", 0o700); err != nil {
			return err
		}
		if f.finishRemove(r.Name) {
			say(out, "Deleted %s, the file an interrupted qm mcp remove %s left\n", f.at(stagedName(r.Name)), r.Name)
		}
		if rollback, err = f.create(r.Name, data); err != nil {
			return err
		}
		entry.Config = f.at(fileName(r.Name))
	}
	if err := entry.Check(); err != nil {
		rollback()
		return fmt.Errorf("%s: %s", r.Name, hideAddress(err.Error(), r.Connector))
	}
	cat[r.Name] = entryMap(entry)
	m["mcp"] = cat
	if err := saveCatalogue(cfgPath, m, existed, out); err != nil {
		rollback()
		return err
	}
	say(out, "Added %s: %s\n", r.Name, describe(entry, data != nil))
	return nil
}

// lockConfig takes the lock of a qm command's read, change and write of the
// config at cfgPath (qm mcp's, and qm init's write): an exclusive flock on
// .config.lock next to it, waited for. The returned function releases it.
func lockConfig(cfgPath string) (func(), error) {
	dir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".config.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock of the config: %w", err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock of the config: %w", err)
	}
	return func() { _ = f.Close() }, nil
}

// claudeServerAt is the name of the server of the user's Claude Code config
// (its mcpServers) at address that --from-claude would take, "" for none or
// when the config cannot be read: a regular file, read bounded, so a FIFO
// there cannot hold qm.
func claudeServerAt(address string) string {
	path, err := paths.ClaudeJSON()
	if err != nil {
		return ""
	}
	b, err := config.ReadRegular(path, config.MaxReadFile)
	if err != nil {
		return ""
	}
	var c struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	for _, name := range slices.Sorted(maps.Keys(c.Servers)) {
		d, err := config.CheckMCPDefinition(c.Servers[name])
		if err == nil && config.CheckMCPName(name) == nil && d.URL == address {
			return name
		}
	}
	return ""
}

// MCPRemove removes the entry name from the catalogue, and its file only
// when qm can prove it wrote it (removeOwnFile). The file is set aside
// before the config is saved and put back when the save fails, so the entry
// and its file stay together; a remove interrupted in between is finished by
// the next qm mcp remove (or add) of the same name.
func MCPRemove(name string, out io.Writer) error {
	cfgPath, err := config.Path()
	if err != nil {
		return err
	}
	unlock, err := lockConfig(cfgPath)
	if err != nil {
		return err
	}
	defer unlock()
	m, existed, err := readConfigMap(cfgPath)
	if err != nil {
		return err
	}
	cat, err := catalogue(m)
	if err != nil {
		return err
	}
	e, ok := cat[name]
	if !ok {
		if !config.ValidMCPName(name) {
			return usagef("%s is not a catalogue name: lower-case letters, digits and hyphens, starting with a letter or a digit, at most 64", ShownArg(name))
		}
		if f, err := openMCPFolder(false); err == nil {
			done := f.finishRemove(name)
			f.close()
			if done {
				say(out, "Deleted %s, the file an interrupted qm mcp remove %s left\n", filepath.Join(f.path, stagedName(name)), name)
				return nil
			}
		}
		names := "it is empty"
		if len(cat) > 0 {
			names = "it has " + plain.Line(strings.Join(slices.Sorted(maps.Keys(cat)), ", "))
		}
		return fmt.Errorf("%q is not in the mcp catalogue; %s", name, names)
	}
	var file string
	if obj, isObj := e.(map[string]any); isObj {
		file, _ = obj["config"].(string)
	}
	delete(cat, name)
	done := "Removed " + plain.Line(name)
	var rm removal
	if file != "" {
		if rm, err = removeOwnFile(name, file, cat, m); err != nil {
			return err
		}
		done += "; " + rm.said
	}
	m["mcp"] = cat
	if err := saveCatalogue(cfgPath, m, existed, out); err != nil {
		if rm.undo != nil {
			switch uerr := rm.undo(); {
			case errors.Is(uerr, errStagedChanged):
				return fmt.Errorf("%w; and its file, set aside as %s, changed since, so qm kept it there: move it back to %s yourself, or delete it", err, plain.Line(rm.staged), plain.Line(file))
			case errors.Is(uerr, fs.ErrExist):
				return fmt.Errorf("%w; and its file, set aside as %s, could not be put back: %s; both are kept, so choose one and move the other away", err, plain.Line(rm.staged), plain.Line(uerr.Error()))
			case uerr != nil:
				return fmt.Errorf("%w; and its file, set aside as %s, could not be put back (%v): qm mcp remove %s puts it back", err, plain.Line(rm.staged), uerr, name)
			}
		}
		return err
	}
	if rm.commit != nil {
		done += rm.commit()
	}
	say(out, "%s\n", done)
	return nil
}

// removal is what removeOwnFile did: said, for the user; when it set the
// file aside, undo puts it back and commit deletes it, after the config is
// saved, with what commit returns added to said.
type removal struct {
	said   string
	staged string
	undo   func() error
	commit func() string
}

// removeOwnFile sets aside the entry name's file when qm can prove it wrote
// it: a valid name, file exactly its path in a checked MCPDir, a regular
// file that matches its ownership record, and no other entry or project_mcp
// that reaches it by any spelling (rest is the catalogue without the entry,
// m the config). Any other file is kept and said. An error means the file
// is where it was and the entry must stay.
func removeOwnFile(name, file string, rest map[string]any, m map[string]any) (removal, error) {
	shown := plain.Line(file)
	kept := func(why string) (removal, error) {
		return removal{said: "kept its file " + shown + " (" + why + ")"}, nil
	}
	if !config.ValidMCPName(name) {
		return kept("the name is not one qm writes a file for")
	}
	if own, err := ownFile(name); err != nil || file != own {
		return kept("qm did not write it")
	}
	f, err := openMCPFolder(false)
	var unsafe unsafeFolder
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return removal{said: "its file " + shown + " was gone already"}, nil
	case errors.As(err, &unsafe):
		return kept(unsafe.why)
	case err != nil:
		return removal{}, fmt.Errorf("its folder cannot be opened, so %s stays in the catalogue: %w; fix it, then run qm mcp remove %s again", name, err, name)
	}
	keep := func() { f.close() }
	if err := f.recoverRemove(name); err != nil {
		keep()
		return removal{}, fmt.Errorf("its file %s, set aside by an interrupted remove, cannot be put back, so %s stays in the catalogue: %w", shown, name, err)
	}
	base := fileName(name)
	fi, err := f.root.Lstat(base)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		_ = f.root.Remove(ownerName(name))
		keep()
		return removal{said: "its file " + shown + " was gone already"}, nil
	case err != nil:
		keep()
		return removal{}, fmt.Errorf("its file %s cannot be checked, so %s stays in the catalogue: %w; fix it, then run qm mcp remove %s again", shown, name, err, name)
	case !fi.Mode().IsRegular():
		keep()
		return kept("not a regular file, so not one qm wrote")
	}
	if user := usedBy(file, fi, rest, m); user != "" {
		keep()
		return kept(user)
	}
	ofi, ok := f.owned(name, base)
	if !ok {
		keep()
		return kept("qm has no record that it wrote this file as it is now")
	}
	staged := f.at(stagedName(name))
	if err := f.move(base, stagedName(name), ofi); err != nil {
		keep()
		if errors.Is(err, fs.ErrExist) {
			return removal{}, fmt.Errorf("%s is in the way, so %s stays in the catalogue: move it away, then run qm mcp remove %s again", plain.Line(staged), name, name)
		}
		return removal{}, fmt.Errorf("its file %s cannot be deleted, so %s stays in the catalogue: %w; fix it, then run qm mcp remove %s again", shown, name, err, name)
	}
	return removal{
		said:   "deleted its file " + shown + " (qm wrote it)",
		staged: staged,
		undo: func() error {
			defer keep()
			if !f.stillStaged(name, ofi) {
				return fmt.Errorf("%s is gone or changed since qm set it aside, so qm kept it: %w", plain.Line(staged), errStagedChanged)
			}
			return f.move(stagedName(name), base, ofi)
		},
		commit: func() string {
			defer keep()
			// The set-aside file is deleted only while it is the one qm
			// moved there, as its record says: bytes, inode and time.
			_, err := f.root.Lstat(stagedName(name))
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err == nil && !f.stillStaged(name, ofi):
				return "; but " + plain.Line(staged) + " is no longer the file qm set aside, so it was kept"
			case err == nil:
				err = f.root.Remove(stagedName(name))
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "; but " + plain.Line(staged) + " could not be deleted (" + plain.Line(err.Error()) + "): delete it, or run qm mcp remove " + name + " again"
			}
			_ = f.root.Remove(ownerName(name))
			return ""
		},
	}, nil
}

// usedBy says what else in the config m reaches the file own, which fi
// describes: another catalogue entry (of rest) or a project_mcp repository,
// by any spelling (a path relative to its repository, a link, dot
// segments), or a reference qm cannot resolve, which may; "" for nothing.
func usedBy(own string, fi fs.FileInfo, rest map[string]any, m map[string]any) string {
	reaches := func(ref string) (bool, bool) { // reaches it, resolved
		if !filepath.IsAbs(ref) {
			return false, false
		}
		if filepath.Clean(ref) == own {
			return true, true
		}
		other, err := os.Stat(ref)
		switch {
		case err == nil:
			return os.SameFile(fi, other), true
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			return false, true
		}
		return false, false
	}
	for _, other := range slices.Sorted(maps.Keys(rest)) {
		obj, ok := rest[other].(map[string]any)
		if !ok {
			continue
		}
		ref, ok := obj["config"].(string)
		if !ok || ref == "" {
			continue
		}
		switch hit, resolved := reaches(ref); {
		case hit:
			return "entry " + plain.Line(other) + " names it too"
		case !resolved:
			return "entry " + plain.Line(other) + " names a file qm cannot resolve, which may be this one"
		}
	}
	pm, ok := m["project_mcp"].(map[string]any)
	if !ok {
		if m["project_mcp"] != nil {
			return "project_mcp is not an object qm can read, so it may name this file"
		}
		return ""
	}
	for _, repo := range slices.Sorted(maps.Keys(pm)) {
		ref, ok := pm[repo].(string)
		if pm[repo] == nil || ok && ref == "" {
			continue
		}
		if ok && !filepath.IsAbs(ref) && filepath.IsAbs(repo) {
			ref = filepath.Join(repo, ref)
		}
		switch hit, resolved := reaches(ref); {
		case hit:
			return "project_mcp of " + plain.Line(repo) + " names it too"
		case !ok || !resolved:
			return "project_mcp of " + plain.Line(repo) + " names a file qm cannot resolve, which may be this one"
		}
	}
	return ""
}

// ShownArg is an argument of qm mcp as an error may quote it: quoted when it
// is short and plain, else a placeholder, as an argument that looks like an
// address or a flag value may hold a token.
func ShownArg(s string) string {
	if len(s) <= 64 && !strings.ContainsAny(s, ":/@?#=%&") && plain.Exact(s) {
		return strconv.Quote(s)
	}
	return "the argument given"
}

// MCPList prints each catalogue entry: its file and whether it can be read
// (and qm wrote it), the servers in it by name, its patterns; then the
// project_mcp files, a relative one read against its repository. Never a
// header, a token or any other text of a file, and an address only without
// its user and query parts. A config that cannot be read is an error; each
// entry is read on its own, so every entry qm can decode is listed before an
// error that names each invalid one.
func MCPList(out io.Writer) error {
	cfgPath, err := config.Path()
	if err != nil {
		return err
	}
	m, _, err := readConfigMap(cfgPath)
	if err != nil {
		return fmt.Errorf("the config cannot be listed: %w", err)
	}
	cfg, bad := listedMCP(m)
	if len(bad) == 0 {
		// What qm mcp does not read itself, the rest of the config, is
		// checked as every qm command checks it.
		if _, err := config.Load(); err != nil {
			bad = append(bad, err)
			for _, e := range cfg.MCP {
				if e.Connector != "" {
					bad[0] = errors.New(hideAddress(bad[0].Error(), e.Connector))
				}
			}
		}
	}
	if len(cfg.MCP) == 0 && len(bad) == 0 {
		say(out, "The mcp catalogue is empty: qm mcp add NAME (--url URL | --file FILE | --from-claude SERVER | --connector ADDRESS) [--match TEXT]... adds one.\n")
	}
	folder, ferr := openMCPFolder(false)
	if ferr == nil {
		defer folder.close()
	}
	for _, name := range cfg.MCPNames() {
		e := cfg.MCP[name]
		say(out, "%s\n", plain.Line(name))
		if e.Connector != "" {
			say(out, "  connector: %s (an account connector: the worker starts with an allowlist)\n", redactAddress(e.Connector))
		} else {
			own, _ := ownFile(name)
			byQM := false
			if ferr == nil && e.Config == own {
				_, byQM = folder.owned(name, fileName(name))
			}
			writeFileLine(out, "  ", "file", e.Config, byQM)
		}
		if len(e.Match) == 0 {
			say(out, "  match: none (given only with --mcp %s)\n", plain.Line(name))
			continue
		}
		q := make([]string, len(e.Match))
		for i, m := range e.Match {
			q[i] = fmt.Sprintf("%q", plain.Line(m))
		}
		say(out, "  match: %s\n", strings.Join(q, ", "))
	}
	if len(cfg.ProjectMCP) > 0 {
		say(out, "project_mcp (every worker of the repository):\n")
		for _, repo := range slices.Sorted(maps.Keys(cfg.ProjectMCP)) {
			say(out, "  %s: ", plain.Line(repo))
			writeFileLine(out, "    ", "", cfg.ProjectMCPFile(repo), false)
			if main, ok := claudecode.MainWorktree(repo); ok && main != "" && main != filepath.Clean(repo) {
				say(out, "    not used: qm reads the project_mcp of the main checkout, %s\n", plain.Line(main))
			}
		}
	}
	if ferr == nil {
		for _, name := range folder.staged() {
			at := plain.Line(folder.at(stagedName(name)))
			if _, ok := folder.owned(name, stagedName(name)); !ok {
				say(out, "%s: not the file a qm mcp remove %s set aside, as qm has no record of it as it is now, so qm keeps it: delete it or move it away\n", at, name)
				continue
			}
			say(out, "%s: set aside by a qm mcp remove %s that was interrupted; qm mcp remove %s finishes it\n", at, name, name)
		}
	}
	return errors.Join(bad...)
}

// listedMCP reads the catalogue and project_mcp of the config map m entry
// by entry: each one it can decode (listed, with its address redacted, even
// when invalid), and an error for each invalid one, by name.
func listedMCP(m map[string]any) (config.Config, []error) {
	var cfg config.Config
	var bad []error
	cfg.MCP = map[string]config.MCPServer{}
	cat, err := catalogue(m)
	if err != nil {
		bad = append(bad, err)
	}
	for _, name := range slices.Sorted(maps.Keys(cat)) {
		var e config.MCPServer
		b, _ := json.Marshal(cat[name])
		switch {
		case !config.ValidMCPName(name):
			bad = append(bad, fmt.Errorf("mcp[%q]: the name must be lower-case letters, digits and hyphens, starting with a letter or a digit, at most 64", plain.Line(name)))
			continue
		case cat[name] == nil, json.Unmarshal(b, &e) != nil:
			bad = append(bad, fmt.Errorf("mcp[%q]: not an entry qm reads (an object: config, a path, or connector, an address; match, a list of texts)", name))
			continue
		}
		if err := e.Check(); err != nil {
			bad = append(bad, fmt.Errorf("mcp[%q]: %s", name, hideAddress(err.Error(), e.Connector)))
		}
		cfg.MCP[name] = e
	}
	switch pm := m["project_mcp"].(type) {
	case nil:
	case map[string]any:
		cfg.ProjectMCP = map[string]string{}
		for _, repo := range slices.Sorted(maps.Keys(pm)) {
			switch f := pm[repo].(type) {
			case nil:
			case string:
				if f != "" {
					cfg.ProjectMCP[repo] = f
				}
			default:
				bad = append(bad, fmt.Errorf("project_mcp[%q]: not a path", plain.Line(repo)))
			}
		}
	default:
		bad = append(bad, errors.New("the config's project_mcp is not an object"))
	}
	return cfg, bad
}

// redactAddress is an address as qm prints it: config.RedactURL (scheme,
// host and path), with "?…" for a query; never its user part, query or
// fragment, which may hold a secret.
func redactAddress(raw string) string {
	s := config.RedactURL(raw)
	if s == "" {
		return "(an address that does not parse)"
	}
	if u, err := url.Parse(raw); err == nil && (u.RawQuery != "" || u.ForceQuery) {
		s += "?…"
	}
	return plain.Line(s)
}

// hideAddress is msg with each copy of address, quoted or not, in its
// redacted form.
func hideAddress(msg, address string) string {
	if address == "" {
		return msg
	}
	r := redactAddress(address)
	msg = strings.ReplaceAll(msg, strconv.Quote(address), strconv.Quote(r))
	msg = strings.ReplaceAll(msg, fmt.Sprintf("%q", address), strconv.Quote(r))
	return strings.ReplaceAll(msg, address, r)
}

// writeFileLine prints a server file: "<indent><label>: PATH (readable)"
// then its servers' names, or why it cannot be read. label "" prints the
// path alone (the caller wrote the start of the line).
func writeFileLine(out io.Writer, indent, label, path string, own bool) {
	if label != "" {
		say(out, "%s%s: ", indent, label)
	}
	state := "readable"
	if own {
		state += ", written by qm"
	}
	servers, err := config.ReadMCPFile(path)
	if err != nil {
		say(out, "%s (not readable: %s)\n", plain.Line(path), plain.Line(readProblem(err)))
		return
	}
	names := slices.Sorted(maps.Keys(servers))
	for i, n := range names {
		names[i] = plain.Line(n)
	}
	say(out, "%s (%s)\n", plain.Line(path), state)
	say(out, "%sservers: %s\n", indent, strings.Join(names, ", "))
}

// readProblem is what ReadMCPFile's error says after the file's name.
func readProblem(err error) string {
	s := err.Error()
	for _, cut := range []string{" cannot be read: ", " is not ", " defines "} {
		if _, after, ok := strings.Cut(s, cut); ok {
			if cut == " cannot be read: " {
				return after
			}
			return strings.TrimSpace(cut) + " " + after
		}
	}
	return s
}

// catalogue is the config map's mcp object; a missing or null one is
// empty, any other value an error.
func catalogue(m map[string]any) (map[string]any, error) {
	switch v := m["mcp"].(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		return v, nil
	}
	return nil, errors.New("the config's mcp is not an object; fix it by hand, then run qm mcp again")
}

// entryMap is the catalogue entry as written to the config.
func entryMap(e config.MCPServer) map[string]any {
	out := map[string]any{}
	if e.Config != "" {
		out["config"] = e.Config
	}
	if e.Connector != "" {
		out["connector"] = e.Connector
	}
	if len(e.Match) > 0 {
		out["match"] = e.Match
	}
	return out
}

// saveCatalogue writes the config map m to path, first backing up the file
// it replaces when there was one, under a name it creates exclusively.
func saveCatalogue(path string, m map[string]any, existed bool, out io.Writer) error {
	if existed {
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		backup, err := writeBackup(path, old)
		if err != nil {
			return fmt.Errorf("backup of %s: %w", path, err)
		}
		say(out, "Backup: %s\n", backup)
	}
	if _, err := writeConfig(path, m); err != nil {
		return err
	}
	say(out, "Config written: %s\n", path)
	return nil
}

// writeBackup writes data, mode 0600, to the first backup name of path (as
// freeBackupName names them) that it can create exclusively.
func writeBackup(path string, data []byte) (string, error) {
	base := path + ".qm-backup-" + strconv.FormatInt(backupStamp(), 10)
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(name)
			return "", err
		}
		return name, nil
	}
}

// describe says what an added entry is, without any text of its file.
func describe(e config.MCPServer, own bool) string {
	if e.Connector != "" {
		return "account connector " + redactAddress(e.Connector)
	}
	s := "file " + e.Config
	if own {
		s += " (written by qm, mode 0600)"
	}
	if servers, err := config.ReadMCPFile(e.Config); err == nil {
		s += ", servers: " + strings.Join(slices.Sorted(maps.Keys(servers)), ", ")
	}
	return plain.Line(s)
}

// checkURL refuses an address that is not http or https with a host.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.ContainsAny(raw, " \t\n") {
		return usagef("--url is not an http or https address with a host")
	}
	return nil
}

// serverFile is a .mcp.json that defines one server, name, as def.
func serverFile(name string, def any) ([]byte, error) {
	b, err := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{name: def}}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// fromClaude is a server file with the definition of server copied whole
// from the user's Claude Code config (its mcpServers), under its own name,
// so a login Claude Code stored for it is found again. A definition Claude
// Code could not load from a file (config.CheckMCPDefinition) is refused by
// the server's name, never quoted.
func fromClaude(server string) ([]byte, error) {
	path, err := paths.ClaudeJSON()
	if err != nil {
		return nil, err
	}
	b, err := config.ReadRegular(path, config.MaxReadFile)
	if err != nil {
		return nil, fmt.Errorf("your Claude Code config %s cannot be read: %w", path, err)
	}
	var c struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(b, &c) != nil {
		return nil, fmt.Errorf("your Claude Code config %s does not parse", path)
	}
	// The value given is never quoted: a token pasted by mistake may be.
	def, ok := c.Servers[server]
	if !ok {
		have := "it has none"
		if len(c.Servers) > 0 {
			have = "it has " + strings.Join(slices.Sorted(maps.Keys(c.Servers)), ", ")
		}
		return nil, fmt.Errorf("the server given to --from-claude is not an MCP server of your Claude Code config (the mcpServers of %s); %s. A claude.ai connector is added with --connector ADDRESS", path, plain.Line(have))
	}
	_, err = config.CheckMCPDefinition(def)
	if err == nil {
		err = config.CheckMCPName(server)
	}
	if err != nil {
		return nil, fmt.Errorf("the server given to --from-claude, in your Claude Code config: %v, so a worker could not load it", err)
	}
	return serverFile(server, def)
}

// userFile is the absolute path of a .mcp.json the user keeps: it must
// define a server, and not be in MCPDir, whose files qm mcp remove deletes.
// Its errors never quote the path given: a token pasted by mistake may be.
func userFile(file string) (string, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	const shown = "the file given to --file"
	dir, err := MCPDir()
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(dir, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%s is in %s, the folder of the files qm writes; keep your own file elsewhere", shown, dir)
	}
	if _, err := config.ReadMCPFile(abs); err != nil {
		msg := strings.ReplaceAll(err.Error(), "its file "+abs, shown)
		return "", errors.New(strings.ReplaceAll(msg, abs, shown))
	}
	return abs, nil
}
