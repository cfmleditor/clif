package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/vfs"
)

// An open document's parse is of its buffer, so nothing that happens to the
// file or the index may take it: without it, call hierarchy, highlighting and
// completion answered less until the next edit, and type hierarchy failed.
func TestAnOpenDocumentKeepsItsParse(t *testing.T) {
	const src = "component {\n\tfunction a( b ) {\n\t\treturn b;\n\t}\n}\n"

	for name, disturb := range map[string]func(t *testing.T, s *Server, path string){
		"its file is deleted": func(t *testing.T, s *Server, path string) {
			t.Helper()

			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}

			s.applyWatchedFileChange(path, protocol.FileChangeTypeDeleted)
		},
		"every cache is cleared": func(t *testing.T, s *Server, _ string) {
			t.Helper()

			if _, err := s.cmdRestartDaemon(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "Open.cfc")
			writeTestFile(t, path, src)

			s := newTestServer()
			s.FS = vfs.OS{}
			s.WorkspaceFolders = []string{dir}
			docURI := uri.File(path)

			s.setDocument(docURI, src)
			s.reparseDocument(docURI, src)

			disturb(t, s, path)

			for range 20 {
				if pr := s.parseResultOf(docURI); pr == nil {
					t.Fatal("the open document has no parse")
				}

				time.Sleep(5 * time.Millisecond)
			}

			if got := s.typeHierarchyTargetAt(docURI, src, protocol.Position{Line: 2, Character: 10}, dir); got != "" {
				t.Errorf("target %q", got)
			}
		})
	}
}
