package index

import (
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/uri"
)

// A file only a lookup has read is found by its path, never by its bare name:
// which such files are read depends on what a parallel scan resolved first.
func TestAFileReadOnDemandIsNotFoundByName(t *testing.T) {
	const src = `<cfcomponent persistent="true" entityname="cbThing"><cffunction name="go"></cffunction></cfcomponent>`

	idx := New()
	u := uri.URI("file:///app/vendor/fw/Thing.cfc")

	found := func() []int {
		_, byFile := idx.EntityChoices("thing")

		return []int{len(idx.FindFilesByBasename("thing")), len(idx.NamedEntities("cbthing")), len(byFile)}
	}

	idx.IndexOnDemand(u, src, parser.Parse(u, src))

	if n := found(); n[0]+n[1]+n[2] != 0 {
		t.Errorf("found by name after a lookup read it: %v", n)
	}

	if !idx.HasFile(u) || idx.FunctionInFile(u, "go") == nil {
		t.Error("not indexed for the lookup that read it")
	}

	idx.IndexParsed(u, src, parser.Parse(u, src))

	if n := found(); n[0] != 1 || n[1] != 1 {
		t.Errorf("not found by name once a scan indexed it: %v", n)
	}

	idx.IndexOnDemand(u, src, parser.Parse(u, src))
	idx.RemoveFilesUnder("file:///app")

	if len(idx.onDemand) != 0 {
		t.Errorf("a removed folder's files are still marked: %v", idx.onDemand)
	}
}
