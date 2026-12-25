package main

import (
	"path/filepath"

	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/vfs"
)

// cliWorkspaceFolders gives resolution the same roots the command uses when
// workspacePaths is omitted. A config containing only presets or mappings must
// not remove the command's workspace. Explicit workspacePaths retain priority.
// File targets contribute their directory to lookup, without widening the scan.
//
// So does the config's own directory, last, when it is above a path: it is the
// project. A run on `skeleton` alone reported `extends="framework.one"` as
// missing, where one on the whole project found it.
func cliWorkspaceFolders(fsys vfs.FS, cfg *daemon.Config, paths []string) []string {
	if cfg != nil {
		if roots := cfg.WorkspaceFolders(); len(roots) > 0 {
			return roots
		}
	}

	var roots []string

	seen := map[string]bool{}

	configDir := ""
	if cfg != nil {
		configDir = filepath.Dir(cfg.Path)
	}

	above := false

	for _, path := range paths {
		info, err := fsys.Stat(path)
		if err != nil {
			continue
		}

		if !info.IsDir() {
			path = filepath.Dir(path)
		}

		root, err := filepath.Abs(path)
		if err != nil || seen[root] {
			continue
		}

		seen[root] = true
		roots = append(roots, root)
		above = above || configDir != "" && report.Within(root, configDir)
	}

	if above && !seen[configDir] {
		roots = append(roots, configDir)
	}

	return roots
}
