package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/IZZY-Agency/quartermaster/internal/setup"
)

const mcpUsage = `usage:
  qm mcp list
  qm mcp add NAME (--url URL | --file FILE | --from-claude SERVER | --connector ADDRESS) [--match TEXT]...
  qm mcp remove NAME

The config's mcp catalogue: the MCP servers a worker can be given by name,
qm spawn worker --mcp NAME. --url writes a file for one remote HTTP server,
--file names a .mcp.json you keep, --from-claude copies one server of your
Claude Code config, --connector names a claude.ai account connector by its
exact address (http or https, a host and a path, no wildcard, user part or
query). --match TEXT is a pattern that shows a brief needs the server: qm
spawn worker refuses a brief that matches a server it was not given. Files
qm writes go under the config's folder, mode 0600; qm mcp remove deletes
only those. Every change backs up the config. A wrong call exits 2; a
refusal on the config's state (a name taken or not there) exits 1.
`

func init() {
	commands["mcp"] = command{"the catalogue of MCP servers workers can be given: qm mcp list|add|remove", runMCP}
}

func runMCP(args []string, stdout, stderr io.Writer) int {
	if isHelp(args) {
		_, _ = fmt.Fprint(stdout, mcpUsage)
		return 0
	}
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, mcpUsage)
		return 2
	}
	var err error
	switch args[0] {
	case "list":
		if len(args) > 1 {
			err = fmt.Errorf("%w: qm mcp list takes no argument", errUsage)
			break
		}
		err = setup.MCPList(stdout)
	case "add":
		err = mcpAdd(args[1:], stdout)
	case "remove":
		if len(args) != 2 || strings.HasPrefix(args[1], "-") {
			err = fmt.Errorf("%w: qm mcp remove takes one NAME", errUsage)
			break
		}
		err = setup.MCPRemove(args[1], stdout)
	default:
		err = fmt.Errorf("%w: unknown subcommand %s (list, add or remove)", errUsage, setup.ShownArg(args[0]))
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage), errors.Is(err, setup.ErrUsage):
		printErr(stderr, "qm mcp", err)
		_, _ = fmt.Fprint(stderr, mcpUsage)
		return 2
	default:
		printErr(stderr, "qm mcp", err)
		return 1
	}
}

// mcpAdd is qm mcp add: NAME first, then its flags.
func mcpAdd(args []string, stdout io.Writer) error {
	var r setup.MCPAddRequest
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		r.Name, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("qm mcp add", flag.ContinueOnError)
	// The parser's own messages may quote a whole argument, an address with
	// its token: they are not printed, and mcpFlagError says what was wrong.
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.URL, "url", "", "the address of one remote HTTP server: qm writes its file")
	fs.StringVar(&r.File, "file", "", "a .mcp.json file you keep: the entry names it where it is")
	fs.StringVar(&r.FromClaude, "from-claude", "", "a server of your Claude Code config: qm copies its definition to a file")
	fs.StringVar(&r.Connector, "connector", "", "the exact address of a claude.ai account connector: http or https, a host and a path, no wildcard, user part or query")
	fs.Func("match", "a text that shows a brief needs the server (case ignored); repeatable", func(v string) error {
		r.Match = append(r.Match, v)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprint(stdout, mcpUsage+"\nqm mcp add flags:\n")
			fs.SetOutput(stdout)
			fs.PrintDefaults()
			return err
		}
		return mcpFlagError(fs, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: an argument after the flags (qm mcp add takes NAME first, then its flags)", errUsage)
	}
	if r.Name == "" {
		return fmt.Errorf("%w: a NAME is required (qm mcp add NAME --url URL, say)", errUsage)
	}
	return setup.MCPAdd(r, stdout)
}

// mcpFlagError is a usage error for the flag parser's err that quotes no
// argument: the parser's own message may hold a whole argument, an address
// with its token, so only the name of a flag qm mcp add has is kept.
func mcpFlagError(fs *flag.FlagSet, err error) error {
	msg := err.Error()
	if name, ok := strings.CutPrefix(msg, "flag needs an argument: -"); ok && fs.Lookup(name) != nil {
		return fmt.Errorf("%w: %s", errUsage, msg)
	}
	if strings.HasPrefix(msg, "flag provided but not defined: ") {
		return fmt.Errorf("%w: a flag qm mcp add does not have (it has --url, --file, --from-claude, --connector and --match)", errUsage)
	}
	return fmt.Errorf("%w: a flag that does not parse (write --flag VALUE or --flag=VALUE)", errUsage)
}
