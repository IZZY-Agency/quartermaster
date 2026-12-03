package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/spawn"
)

// nameList is a flag that may be repeated, each value one name or several
// separated by commas.
type nameList []string

func (l *nameList) String() string { return strings.Join(*l, ",") }

func (l *nameList) Set(v string) error {
	for _, n := range strings.Split(v, ",") {
		n = strings.TrimSpace(n)
		if n == "" {
			return errors.New("an empty name")
		}
		*l = append(*l, n)
	}
	return nil
}

// mcpFlagHelp says where --mcp names come from, in qm spawn worker -h and
// qm route -h.
const mcpFlagHelp = "names from the config's mcp catalogue (qm mcp list)"

// mcpFlags adds --mcp and --without-mcp to fs and returns the request they
// fill.
func mcpFlags(fs *flag.FlagSet) *spawn.MCPRequest {
	var req spawn.MCPRequest
	fs.Var((*nameList)(&req.Given), "mcp", "MCP servers the worker gets, NAME[,NAME], repeatable: "+mcpFlagHelp+"; default none, besides the repository's project_mcp file")
	fs.Var((*nameList)(&req.Without), "without-mcp", "MCP servers the brief matches that this worker does not need, NAME[,NAME], repeatable: "+mcpFlagHelp)
	return &req
}

// planMCP is spawn.PlanMCP for qm route worker, of a worker in repo
// started in cwd: an unknown name is a usage error (exit 2), a refusal an
// error (exit 1).
func planMCP(cfg config.Config, repo, cwd string, brief []byte, req spawn.MCPRequest) (spawn.MCPPlan, error) {
	p, err := spawn.PlanMCP(cfg, repo, cwd, brief, req)
	if errors.Is(err, spawn.ErrInput) {
		return p, fmt.Errorf("%w: %s", errUsage, strings.TrimPrefix(err.Error(), spawn.ErrInput.Error()+": "))
	}
	return p, err
}
