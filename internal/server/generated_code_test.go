package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// "Add action" writes the handler's action inside the component, with the
// file's own indentation and line endings.
func TestAddActionWritesIntoTheComponent(t *testing.T) {
	const args = "event, rc, prc"

	for name, tc := range map[string]struct{ before, after string }{
		"a brace in a comment after it": {
			"component {\n    function a() {\n    }\n}\n// end }\n",
			"component {\n    function a() {\n    }\n\n    function show( " + args + " ) {\n\n    }\n}\n// end }\n",
		},
		"CRLF": {
			"component {\r\n\tfunction a() {\r\n\t}\r\n}\r\n",
			"component {\r\n\tfunction a() {\r\n\t}\r\n\r\n\tfunction show( " + args + " ) {\r\n\r\n\t}\r\n}\r\n",
		},
		"wide characters before the brace": {
			"/* é */ component { function a(){} /* 😀é */ }",
			"/* é */ component { function a(){} /* 😀é */ \n\n\tfunction show( " + args + " ) {\n\n\t}\n}",
		},
		"tags, with the closer in a comment after it": {
			"<cfcomponent>\n  <cffunction name=\"a\">\n  </cffunction>\n</cfcomponent>\n<!--- </cfcomponent> --->\n",
			"<cfcomponent>\n  <cffunction name=\"a\">\n  </cffunction>\n\n  <cffunction name=\"show\" access=\"public\">\n" +
				"    <cfargument name=\"event\">\n    <cfargument name=\"rc\">\n    <cfargument name=\"prc\">\n\n  </cffunction>\n" +
				"</cfcomponent>\n<!--- </cfcomponent> --->\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "Users.cfc")
			if err := os.WriteFile(path, []byte(tc.before), 0o600); err != nil {
				t.Fatal(err)
			}

			action, ok := newTestServer().fixAddMissingAction(&protocol.Diagnostic{}, &routeFixData{
				Kind: "action", Path: path, Method: "show", Component: "handlers.Users",
			})
			if !ok || len(action.Edit.Changes) != 1 {
				t.Fatalf("no action offered: %+v", action)
			}

			for _, edits := range action.Edit.Changes {
				if got := applyTextEdits(t, tc.before, edits); got != tc.after {
					t.Errorf("got\n%q\nwant\n%q", got, tc.after)
				}
			}
		})
	}
}

// A method the interface declares remote or package is written as one: a
// public method does not answer the remote call the interface promises.
func TestInterfaceStubsKeepTheInterfacesAccess(t *testing.T) {
	dir := t.TempDir()

	for name, src := range map[string]string{
		"I.cfc": "interface {\n\tremote any function one();\n\tpackage any function two();\n\tany function three();\n}\n",
		"T.cfc": "<cfinterface>\n<cffunction name=\"four\" access=\"remote\"></cffunction>\n</cfinterface>",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := newTestServer()

	stubs := func(name, src string) string {
		u := uri.File(filepath.Join(dir, name))
		openDoc(t, s, u, src)

		plan := s.implementsPlan(u, src, protocol.Range{})
		out := ""

		for _, action := range plan.actions {
			if len(action.stubs) == 4 {
				out = applyTextEdits(t, src, []protocol.TextEdit{insertStubs(src, plan.end, plan.tags, action.stubs)})
			}
		}

		return out
	}

	expect := func(got string, wants ...string) {
		t.Helper()

		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("no %q in\n%s", want, got)
			}
		}
	}

	expect(stubs("A.cfc", "component implements=\"I,T\" {\n}\n"),
		"remote any function one(", "package any function two(", "public any function three(", "remote function four(")
	expect(stubs("B.cfc", "<cfcomponent implements=\"I,T\">\n</cfcomponent>\n"),
		`name="one" access="remote"`, `name="two" access="package"`, `name="three" access="public"`, `name="four" access="remote"`)
}
