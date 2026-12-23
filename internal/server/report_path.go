package server

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/confine"
)

// writeRoots returns the symlink-resolved directories beneath which LSP
// commands may write generated reports and code maps. When the editor reported
// open workspace folders, only those folders (plus the governing config's
// directory, if any) are trusted — never workspacePaths from a repository's
// .clif.json, which could list "/" there. When no editor roots were reported
// (e.g. a test or headless session configured solely via WorkspaceFolders), it
// falls back to searchRoots.
func (s *Server) writeRoots() []string {
	open := s.editorRoots()
	if len(open) > 0 {
		roots := slices.Clone(open)
		if p, _ := s.governingConfig(); p != "" {
			roots = append(roots, filepath.Dir(p))
		}

		return confine.Roots(roots...)
	}

	return confine.Roots(s.searchRoots()...)
}

// defaultWriteRoot returns the default workspace directory for reports and code
// maps whose command did not specify a source file, preferring the editor's
// opened workspace root over workspacePaths from .clif.json.
func (s *Server) defaultWriteRoot() string {
	if open := s.editorRoots(); len(open) > 0 {
		return open[0]
	}

	if roots := s.searchRoots(); len(roots) > 0 {
		return roots[0]
	}

	return ""
}

// reportPath is where a report named base is written in dir, or an error when
// it would land outside the workspace.
//
// Both halves come from a command's arguments: findRefs names its report after
// the function it was asked about and writes it beside the source file it was
// given, and exportDeps after the function or the document it was given. The
// editor checks neither, so a name holding "../", a symlinked parent directory,
// or a document outside the workspace could put a file anywhere the server
// could write.
func (s *Server) reportPath(dir, base string) (string, error) {
	if base == "." || base == ".." || base != filepath.Base(base) || strings.ContainsAny(base, `/\`) {
		return "", fmt.Errorf("refusing a report name that is not a plain file name: %q", base)
	}

	roots := s.writeRoots()
	if len(roots) == 0 {
		return "", fmt.Errorf("refusing to write a report outside the workspace: %s", dir)
	}

	if _, err := confine.Check(dir, roots); err != nil {
		return "", fmt.Errorf("refusing to write a report outside the workspace: %s", dir)
	}

	return filepath.Join(dir, base), nil
}

// insideDir reports whether path is root or lies beneath it.
func insideDir(root, path string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}

	return confine.Within(abs, []string{rootAbs})
}

// reportPerm is owner-only: a report can quote the source it was made from, and
// nothing but the user who asked for it needs to read it.
const reportPerm = 0o600

// writeReport writes a report the server generated to path.
//
// It goes through an os.Root on the report's directory. reportPath and
// codeMapOutputPath check the path as text, which a symlink planted where the
// report goes defeats: the write would follow it to wherever it points. The
// root refuses that. Only the file name is confined, not the directories above
// it, so a workspace reached through a symlinked directory still gets its
// reports.
func writeReport(path string, data []byte) error {
	f, err := createReport(path)
	if err != nil {
		return err
	}

	if _, err := f.Write(data); err != nil {
		_ = f.Close()

		return err
	}

	return f.Close()
}

// createReport is writeReport for a report written as a stream. The file stays
// usable after the root is closed.
func createReport(path string) (*os.File, error) {
	return confine.CreateNamed(path, reportPerm)
}
