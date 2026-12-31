package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// ColdBox registers the handlers in every folder below handlers/, by their
// dotted path, and runs index() where an event names only the handler. An
// event was followed one folder deep, and never to index().
func TestAnEventReachesAHandlerInAnyFolder(t *testing.T) {
	root := t.TempDir()
	on := true
	action := "component {\n\tfunction index( event, rc, prc ) {}\n\tfunction save( event, rc, prc ) {}\n}\n"

	s := newTestServer()
	s.workspaceRoots = []string{root}

	handlers := []string{"Main", "po/PurchaseOrder", "a/b/Order", "a/b/c/Deep", "a/b/c/d/e/f/g/Last"}
	for _, h := range handlers {
		file := filepath.Join(root, "handlers", filepath.FromSlash(h)+".cfc")
		writeTestFile(t, file, action)
		s.index.IndexFile(cfpath.ToURI(file), action)
	}

	resolved := config.Resolve(&config.JSON{Frameworks: []string{"coldbox"}, Features: &config.Features{RouteDiagnostics: &on}}, root)
	s.Routes, s.Features = resolved.Routes, resolved.Features

	links := filepath.Join(root, "handlers", "Links.cfc")

	for _, h := range handlers {
		name := strings.ReplaceAll(h, "/", ".")
		events := []string{name + ".save", name + ".index"}

		if strings.Contains(name, ".") {
			events = append(events, name)
		}

		for _, event := range events {
			src := "component { function go() { relocate( \"" + event + "\" ); } }"
			want := cfpath.ToURI(filepath.Join(root, "handlers", filepath.FromSlash(h)+".cfc"))

			if got := s.routeLinks(links, src); len(got) != 1 || got[0].Target == nil || *got[0].Target != want {
				t.Errorf("%s links to %+v, want %s", event, got, want)
			}

			if diags := s.routeDiagnosticsFor(links, src); len(diags) != 0 {
				t.Errorf("%s: %+v", event, diags)
			}
		}
	}

	for event, want := range map[string]string{
		"a.b.Order.gone": "Route action 'gone' not found on 'handlers.a.b.Order'.",
		"a.b.Gone.save":  "Route target 'a.b.Gone.save' does not exist (no handler 'handlers.a.b.Gone' found).",
	} {
		diags := s.routeDiagnosticsFor(links, "component { function go() { relocate( \""+event+"\" ); } }")
		if len(diags) != 1 || diags[0].Message != protocol.String(want) {
			t.Errorf("%s: %+v, want %q", event, diags, want)
		}
	}

	var offered []string
	for _, c := range s.enumerateControllerCandidates(s.routeResolver(), "", false) {
		offered = append(offered, c.Value)
	}

	for _, h := range handlers {
		if event := strings.ReplaceAll(h, "/", ".") + ".save"; !slices.Contains(offered, event) {
			t.Errorf("%s is not offered: %q", event, offered)
		}
	}
}
