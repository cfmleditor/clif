package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"go.lsp.dev/protocol"
)

// What a callback calls its own is nothing to the code around it: the same
// name there is a function's, a property's or a shared variable's.
func TestACallbacksOwnNameEndsWithTheCallback(t *testing.T) {
	const head = "component {\nproperty name=\"rows\";\n"

	for _, tc := range []struct{ name, src, def, refs string }{
		{
			"a call beside a parameter",
			head + "function f( list ) {\nlist.each( function( save ) { save(); } );\nsa|ve();\n}\nfunction save() {}\n}",
			"Kid.cfc:7:9", "Kid.cfc:5:0 Kid.cfc:7:9",
		},
		{
			"a call beside an arrow's parameter",
			head + "function f( list ) {\nlist.each( ( save ) => save.x );\nlist.each( save => save.x );\nsa|ve();\n}\nfunction save() {}\n}",
			"Kid.cfc:8:9", "Kid.cfc:6:0 Kid.cfc:8:9",
		},
		{
			"a call beside a callback's variable",
			head + "function f( list ) {\nlist.each( ( z ) => { var save = z; } );\nsa|ve();\n}\nfunction save() {}\n}",
			"Kid.cfc:7:9", "Kid.cfc:5:0 Kid.cfc:7:9",
		},
		{
			"the parameter itself",
			head + "function f( list ) {\nlist.each( function( save ) { return sa|ve; } );\nsave();\n}\nfunction save() {}\n}",
			"Kid.cfc:4:21", "Kid.cfc:4:21 Kid.cfc:4:37",
		},
		{
			"an arrow's parameter without brackets, on its own name",
			head + "function f( list ) {\nlist.each( sa|ve => save.x );\n}\n}",
			"Kid.cfc:4:11", "Kid.cfc:4:11 Kid.cfc:4:19",
		},
		{
			"a property beside a parameter",
			head + "function f( list ) {\nlist.each( function( rows ) { return rows; } );\nreturn ro|ws;\n}\n}",
			"Kid.cfc:2:15", "Kid.cfc:2:15 Kid.cfc:5:7",
		},
		{
			"a property used beside a parameter, asked for elsewhere",
			head + "function f( list ) {\nlist.each( ( rows ) => { return rows; } );\nreturn rows;\n}\nfunction g() { return variables.ro|ws; }\n}",
			"Kid.cfc:2:15", "Kid.cfc:2:15 Kid.cfc:5:7 Kid.cfc:7:32",
		},
		{
			"the function's own variable, which a callback has too",
			head + "function f( list ) {\nvar rows = 1;\nlist.each( function( rows ) { return rows; } );\nreturn ro|ws;\n}\n}",
			"Kid.cfc:4:4", "Kid.cfc:4:4 Kid.cfc:6:7",
		},
		{
			"the function's own argument, which a callback has too",
			head + "function f( rows ) {\nrows.each( function( rows ) { return rows; } );\nreturn ro|ws;\n}\n}",
			"Kid.cfc:3:12", "Kid.cfc:3:12 Kid.cfc:4:0 Kid.cfc:5:7",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			def, refs := argumentAnswers(t, nil, tc.src)
			if def != tc.def || refs != tc.refs {
				t.Errorf("definition %q, references %q\nwant        %q,            %q", def, refs, tc.def, tc.refs)
			}
		})
	}
}

// Rename follows the call beside the callback, and leaves the one in it, which
// calls what the callback was passed.
func TestRenameFromACallBesideACallbacksName(t *testing.T) {
	t.Parallel()

	const src = "component {\nfunction f( list ) {\nlist.each( ( save ) => { save(); } );\nsave();\n}\nfunction save() {}\nfunction g( list ) {\nlist.each( function( save ) { return save; } );\nreturn save;\n}\n}"

	s, docURI := renameServer(t, src)

	edit, err := renameTo(t, s, docURI, 3, 1, "store")
	if err != nil {
		t.Fatal(err)
	}

	var got []int

	for _, edits := range edit.Changes {
		for _, e := range edits {
			got = append(got, int(e.Range.Start.Line))
		}
	}

	slices.Sort(got)

	if want := []int{3, 5}; !slices.Equal(got, want) {
		t.Errorf("renamed on lines %v, want %v", got, want)
	}

	// Where no function has the name, the reason is still the callback's.
	s, docURI = renameServer(t, strings.Replace(src, "function save() {}", "", 1))
	if _, err := renameTo(t, s, docURI, 8, 8, "store"); err == nil || !strings.Contains(err.Error(), "takes 'save' as its own argument") {
		t.Errorf("err = %v", err)
	}
}

// Incoming calls and the count above a function look where find references
// does: in the function's own folder too, when a search leaves it out.
func TestCallersInAFolderASearchLeavesOut(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	const kid = "component { function save() {} function f() { save(); } }"

	writeSettingsFixture(t, root, "vendor/lib/Kid.cfc", kid)
	writeSettingsFixture(t, root, "vendor/lib/Page.cfm", "<cfset x = new vendor.lib.Kid().save()>")

	s := newTestServer()
	s.References = true
	s.WorkspaceFolders = []string{root}
	s.indexWorkspace()

	docURI := fileuri.To(filepath.Join(root, "vendor", "lib", "Kid.cfc"))
	openDoc(t, s, docURI, kid)

	items := prepareCallHierarchy(t, s, docURI, protocol.Position{Character: 22})
	if len(items) != 1 {
		t.Fatalf("%d items", len(items))
	}

	if calls := incomingCalls(t, s, &items[0]); len(calls) != 2 {
		t.Errorf("%d callers, want 2: %v", len(calls), calls)
	}

	counts := s.usageCounts(t.Context(), docURI, []string{"save"}, fileuri.Path(docURI), nil)
	if counts["save"] != 2 {
		t.Errorf("%d uses counted, want 2", counts["save"])
	}
}

// A function outside the workspace is called where the hierarchy was asked for,
// a folder a search leaves out among them.
func TestCallersOfAFunctionOutsideTheWorkspaceAreLookedForWhereAsked(t *testing.T) {
	t.Parallel()

	root, lib := t.TempDir(), t.TempDir()

	const spec = "component extends=\"lib.Base\" {\nfunction f() { save(); }\nfunction g() { f(); }\n}"

	writeSettingsFixture(t, lib, "Base.cfc", "component { function save() {} }")
	writeSettingsFixture(t, root, "vendor/app/Spec.cfc", spec)

	s := newTestServer()
	s.References = true
	s.WorkspaceFolders = []string{root}
	s.Mappings = map[string]string{"lib": lib}
	s.indexWorkspace()

	docURI := fileuri.To(filepath.Join(root, "vendor", "app", "Spec.cfc"))
	openDoc(t, s, docURI, spec)

	items := prepareCallHierarchy(t, s, docURI, protocol.Position{Line: 1, Character: 16})
	if len(items) != 1 || !strings.HasSuffix(string(items[0].URI), "Base.cfc") {
		t.Fatalf("items: %v", items)
	}

	calls := incomingCalls(t, s, &items[0])
	if len(calls) != 1 || calls[0].From.Name != "f" {
		t.Fatalf("callers = %v, want f", calls)
	}

	if calls := incomingCalls(t, s, &calls[0].From); len(calls) != 1 || calls[0].From.Name != "g" {
		t.Errorf("callers of f = %v, want g", calls)
	}

	out := outgoingCalls(t, s, &calls[0].From)
	if len(out) != 1 {
		t.Fatalf("calls of f = %v, want save", out)
	}

	if calls := incomingCalls(t, s, &out[0].To); len(calls) != 1 {
		t.Errorf("callers of the save that f calls = %v, want f", calls)
	}
}
