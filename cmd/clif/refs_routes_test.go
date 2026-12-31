package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// A controller's actions are called by no code: a search for one found nothing.
func TestRefsListTheRoutesToAnAction(t *testing.T) {
	root := t.TempDir()

	for rel, src := range map[string]string{
		".clif.json":           `{"frameworks":["coldbox"]}`,
		"handlers/main.cfc":    `component { function save( event ) {} }`,
		"handlers/other.cfc":   "component {\n function go( event ) { relocate( \"main.save\" ); }\n // relocate( \"main.save\" )\n}",
		"config/Router.cfc":    "component { function configure() {\n route( \"/x\" ).withHandler( \"main\" ).toAction( \"save\" );\n route( \"/y\" ).to( \"main.save\" ); } }",
		"views/main/index.cfm": `<input type="hidden" name="event" value="main.save"> <a href="#event.buildLink( 'main.edit' )#">`,
	} {
		file := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var got []string

	for _, e := range routeReferences(vfs.OS{}, []string{root}, "save") {
		got = append(got, fmt.Sprintf("%s:%d %s %s", filepath.Base(e.File), e.Line, e.Function, e.Call))
	}

	if want := "Router.cfc:1 configure route|Router.cfc:2 configure main.save|other.cfc:1 go main.save|index.cfm:0  main.save"; strings.Join(got, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(got, "|"), want)
	}
}
