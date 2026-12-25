package server

import (
	"os"
	"path/filepath"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/vfs"
)

// A changed file is indexed exactly when the scan of the workspace would have
// indexed it, or already has.
func TestAChangedFileTheScanSkipsIsNotIndexed(t *testing.T) {
	dir := t.TempDir()
	vendored := filepath.Join(dir, "vendor", "pkg")

	for _, c := range []struct {
		file  string
		roots []string
		globs []string
		known bool
		want  bool
	}{
		{file: "models/User.cfc", roots: []string{dir}, want: true},
		{file: "vendor/pkg/User.cfc", roots: []string{dir}},
		{file: "node_modules/a/User.cfc", roots: []string{dir}},
		{file: ".claude/worktrees/x/User.cfc", roots: []string{dir}},
		{file: "vendor/pkg/User.cfc", roots: []string{dir, vendored}, want: true},
		{file: "vendor/pkg/User.cfc", roots: []string{dir}, globs: []string{filepath.Join(vendored, "*.cfc")}, want: true},
		{file: "vendor/pkg/User.cfc", roots: []string{dir}, known: true, want: true},
	} {
		path := filepath.Join(dir, filepath.FromSlash(c.file))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		writeCFC(t, path, "component {\n\tfunction find() {}\n}\n")

		s := newTestServer()
		s.FS = vfs.OS{}
		s.WorkspaceFolders = c.roots
		s.IndexGlobs = c.globs

		if c.known {
			s.index.IndexFile(uri.File(path), "component {}")
		}

		s.applyWatchedFileChange(path, protocol.FileChangeTypeChanged)

		if got := s.index.FunctionInFile(uri.File(path), "find") != nil; got != c.want {
			t.Errorf("%s from %v (globs %v, known %v): indexed %v, want %v", c.file, c.roots, c.globs, c.known, got, c.want)
		}
	}
}
