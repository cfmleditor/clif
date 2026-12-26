package server

import (
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// TestRoutesInTheEditorStayInTheirApplication: links go to the application the
// file is in, a view that is there gets no warning whatever its case or depth,
// and a missing one is offered in that application's views.
func TestRoutesInTheEditorStayInTheirApplication(t *testing.T) {
	root := t.TempDir()
	on := true
	src := `component {
	function index( event ) {
		event.setView( "main/Index" );
		event.setView( "main/parts/a/Deep" );
		event.setView( "main/parts/a/Gone" );
		relocate( "main.index" );
	}
}`
	handler := filepath.Join(root, "apps", "one", "handlers", "Main.cfc")
	writeTestFile(t, handler, src)
	writeTestFile(t, filepath.Join(root, "apps", "one", "views", "main", "Index.cfm"), "x")
	writeTestFile(t, filepath.Join(root, "apps", "one", "views", "main", "parts", "a", "Deep.cfm"), "x")
	writeTestFile(t, filepath.Join(root, "views", "main", "index.cfm"), "x")

	s := newTestServer()
	s.workspaceRoots = []string{root}
	resolved := config.Resolve(&config.JSON{
		Frameworks: []string{"coldbox"},
		Features:   &config.Features{RouteDiagnostics: &on},
	}, root)
	s.Routes, s.Features = resolved.Routes, resolved.Features

	links := s.routeLinks(handler, src)
	want := []string{"apps/one/views/main/Index.cfm", "apps/one/views/main/parts/a/Deep.cfm", "apps/one/handlers/Main.cfc"}

	if len(links) != len(want) {
		t.Fatalf("got %d links, want %d: %+v", len(links), len(want), links)
	}

	for i, rel := range want {
		if target := cfpath.ToURI(filepath.Join(root, filepath.FromSlash(rel))); links[i].Target == nil || *links[i].Target != target {
			t.Errorf("link %d goes to %v, want %s", i, links[i].Target, target)
		}
	}

	diags := s.routeDiagnosticsFor(handler, src)
	if len(diags) != 1 {
		t.Fatalf("got %d warnings, want the missing view alone: %+v", len(diags), diags)
	}

	fix, _ := decodeRouteFixData(diags[0].Data)
	if want := filepath.Join(root, "apps", "one", "views", "main", "parts", "a", "Gone.cfm"); fix.Path != want {
		t.Errorf("the view is offered at %s, want %s", fix.Path, want)
	}
}
