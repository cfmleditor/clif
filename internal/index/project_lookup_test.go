package index

import (
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"go.lsp.dev/uri"
)

// A bundled function is indexed once something resolves into it, so an answer
// to a bare name that counted it would change with what had been opened.
func TestABundledFunctionIsNotOneOfTheProjects(t *testing.T) {
	idx := New()
	page := uri.URI("file:///p/Page.cfc")
	log := uri.URI("file:///p/Log.cfc")
	stub := fileuri.To(filepath.Join(frameworkapi.Root, "coldbox", "Binder.cfc"))

	idx.IndexFile(log, "component { function append( message ) { } }")

	for _, stage := range []string{"before", "after"} {
		if def, _, total := idx.LookupPreferred("append", page); total != 1 || def.URI != log {
			t.Errorf("%s the stub: %d called append, want the project's one", stage, total)
		}

		if defs := idx.LookupProject("append"); len(defs) != 1 || defs[0].URI != log {
			t.Errorf("%s the stub: LookupProject gave %d", stage, len(defs))
		}

		idx.IndexFile(stub, "component { function append( any ) { } function onlyHere() { } }")
	}

	if def, _, total := idx.LookupPreferred("onlyHere", page); def != nil || total != 0 {
		t.Errorf("a bundled function alone was answered: %d", total)
	}

	if n := len(idx.Lookup("append")); n != 2 {
		t.Errorf("Lookup gave %d, want both", n)
	}
}
