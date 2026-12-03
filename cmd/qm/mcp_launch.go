package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
)

func init() {
	commands[spawn.MCPLaunchCommand] = command{"start the claude of a worker with MCP servers after checking them again (its launch line runs it)", runMCPLaunch}
}

// execProgram replaces qm with the program argv[0], found on PATH, with
// qm's environment; it returns only on a failure.
var execProgram = func(argv []string) error {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

// runMCPLaunch is qm mcp-launch --servers JSON [--config FILE] -- claude ARGS: the check of
// spawn.GuardLaunch, then claude in qm's place.
func runMCPLaunch(args []string, _, stderr io.Writer) int {
	fs := flag.NewFlagSet(spawn.MCPLaunchCommand, flag.ContinueOnError)
	fs.SetOutput(stderr)
	servers := fs.String("servers", "", "the worker's MCP servers, as its decision record keeps them (JSON)")
	cfgPath := fs.String("config", "", "the config file the spawn read (default: this environment's)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var list []route.MCPServer
	argv := fs.Args()
	if *servers == "" || json.Unmarshal([]byte(*servers), &list) != nil || len(argv) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: qm mcp-launch --servers JSON [--config FILE] -- claude ARGS (the launch line of a worker with MCP servers runs it)")
		return 2
	}
	load := config.Load
	if *cfgPath != "" {
		load = func() (config.Config, error) { return config.LoadFrom(*cfgPath) }
	}
	cfg, err := load()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "qm: MCP servers refused at launch: %v\n", err)
		return 1
	}
	cwd, err := os.Getwd()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "qm: MCP servers refused at launch: %v\n", err)
		return 1
	}
	if err := spawn.GuardLaunch(cfg, list, cwd, argv); err != nil {
		_, _ = fmt.Fprintf(stderr, "qm: %v\n", err)
		return 1
	}
	if err := execProgram(argv); err != nil {
		_, _ = fmt.Fprintf(stderr, "qm: cannot start %s: %v\n", argv[0], err)
		return 1
	}
	return 0
}
