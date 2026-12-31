package main

import (
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap"
)

// The map joins a file to the action where it is declared, inherited or not,
// and to nothing an example in a comment names.
func TestTheMapFollowsAnInheritedAction(t *testing.T) {
	root := writeProject(t, map[string]string{
		".clif.json":           `{"workspaceName":"routes","frameworks":["coldbox"]}`,
		"handlers/Base.cfc":    "component {\n\tfunction pager( event, rc, prc ) {}\n}\n",
		"handlers/Entries.cfc": "component extends=\"Base\" {\n\tfunction index( event, rc, prc ) {}\n}\n",
		"handlers/Links.cfc":   "component {\n\t// relocate( \"entries.index\" )\n\tfunction go( event, rc, prc ) {\n\t\trelocate( \"entries.pager\" );\n\t}\n}\n",
	})

	m, err := buildGraph(&graphFlags{paths: []string{root}, quiet: true})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range m.Edges {
		if e := &m.Edges[i]; e.Kind == codemap.EdgeRoute {
			got = append(got, e.From+" -> "+e.To)
		}
	}

	if want := []string{"handlers/Links.cfc -> handlers/Base.cfc::pager"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
