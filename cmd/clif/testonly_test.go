package main

import (
	"os"

	"github.com/cfmleditor/clif/internal/codemap/mcp"
	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/unresolved"
)

// Shorthands and reference implementations the tests use and the program does
// not, kept here so that the shipped code holds only what runs.

func mcpFindRefs(root, target string, paths []string, limit int) (any, error) {
	return mcpFindRefsWithWorkspace(nil, root, target, paths, limit)
}

func mcpUnresolved(root string, paths []string, globalDefs bool, limit int) (any, error) {
	return mcpUnresolvedWithWorkspace(nil, root, paths, globalDefs, limit)
}

func newMCPLinter(root string) mcp.Linter {
	return newMCPLinterWithWorkspace(nil, root)
}

// unresolvedOptions builds the scan's options from the config, or from the
// paths given when there is none.
func unresolvedOptions(cfg *daemon.Config, args []string, fl *unresolvedFlags) *unresolved.Options {
	return unresolvedOptionsTo(cfg, args, fl, os.Stderr)
}
