package server

import (
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"go.lsp.dev/protocol"
)

// The method called on what `new` constructs is not part of the class's name:
// its arguments are the method's, and the class's own are init's.
func TestANamedArgumentOfAMethodOnANewComponent(t *testing.T) {
	s, root := inheritedVarsServer(t)
	u := fileuri.To(filepath.Join(root, "Maker.cfc"))

	for expr, want := range map[string]string{
		"new Maker().save( na|med=1 )":            "Maker.cfc:3:15",
		"new Maker( sta|rt=1 ).save( named=1 )":   "Maker.cfc:2:15",
		"new Maker().save( 1 ).load( la|st=1 )":   "Maker.cfc:4:15",
		"new Maker( start=1 ).save( na|med=1 )":   "Maker.cfc:3:15",
		"new Maker().save( 1 ).save( na|med = 2)": "Maker.cfc:3:15",
	} {
		at := openCursorDoc(t, s, u, `component {
function init( start ) { return this; }
function save( named ) { return this; }
function load( last ) { return this; }
function f() {
`+expr+`;
}
}`)

		def, err := s.handleDefinition(t.Context(), makeCall(t, "textDocument/definition", protocol.DefinitionParams{TextDocument: at.TextDocument, Position: at.Position}))
		if err != nil {
			t.Fatal(err)
		}

		got := ""
		if loc, ok := def.(protocol.Location); ok {
			got = inheritedLocation(loc)
		}

		if got != want {
			t.Errorf("definition of %s = %q, want %q", expr, got, want)
		}
	}
}
