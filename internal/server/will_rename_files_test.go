package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

func TestWillRenameFiles_CapabilityAdvertised(t *testing.T) {
	s := newTestServer()

	ws := s.capabilities().Workspace
	if ws == nil || ws.FileOperations == nil || len(ws.FileOperations.WillRename.Filters) == 0 {
		t.Fatal("expected Workspace.FileOperations.WillRename capability to be advertised")
	}
}

func TestWillRenameFiles_UpdatesComponentAndIncludeReferences(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "models"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, "services"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, "views"), 0o750); err != nil {
		t.Fatal(err)
	}

	oldCFC := filepath.Join(dir, "models", "User.cfc")
	newCFC := filepath.Join(dir, "models", "Account.cfc")
	oldInclude := filepath.Join(dir, "views", "header.cfm")
	newInclude := filepath.Join(dir, "views", "top_header.cfm")

	if err := os.WriteFile(oldCFC, []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(oldInclude, []byte("<h1>Hi</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	consumerPath := filepath.Join(dir, "services", "UserService.cfc")

	consumerSrc := `import models.User;
component extends="models.User" {
	function make() {
		var a = new models.User();
		var b = createObject("component", "models.User");
		include "../views/header.cfm";
		return a;
	}
}
`
	if err := os.WriteFile(consumerPath, []byte(consumerSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	pagePath := filepath.Join(dir, "views", "index.cfm")

	pageSrc := `<cfinclude template="header.cfm">
<cfinclude template="/views/header.cfm">
`
	if err := os.WriteFile(pagePath, []byte(pageSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.clientDocChanges = false

	params := protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{OldURI: string(cfpath.ToURI(oldCFC)), NewURI: string(cfpath.ToURI(newCFC))},
			{OldURI: string(cfpath.ToURI(oldInclude)), NewURI: string(cfpath.ToURI(newInclude))},
		},
	}

	res, err := s.handleWillRenameFiles(context.Background(), mustMarshal(params))
	if err != nil {
		t.Fatalf("handleWillRenameFiles: %v", err)
	}

	we, ok := res.(*protocol.WorkspaceEdit)
	if !ok || we == nil {
		t.Fatalf("expected non-nil WorkspaceEdit, got %#v", res)
	}

	consumerEdits := we.Changes[cfpath.ToURI(consumerPath)]
	if len(consumerEdits) != 5 {
		t.Fatalf("expected 5 edits in UserService.cfc (import, extends, new, createObject, include), got %d: %+v", len(consumerEdits), consumerEdits)
	}

	for i := range 4 {
		if consumerEdits[i].NewText != "models.Account" {
			t.Errorf("edit %d: want models.Account, got %q", i, consumerEdits[i].NewText)
		}
	}

	if consumerEdits[4].NewText != "../views/top_header.cfm" {
		t.Errorf("include edit: want ../views/top_header.cfm, got %q", consumerEdits[4].NewText)
	}

	pageEdits := we.Changes[cfpath.ToURI(pagePath)]
	if len(pageEdits) != 2 {
		t.Fatalf("expected 2 edits in index.cfm, got %d: %+v", len(pageEdits), pageEdits)
	}

	if pageEdits[0].NewText != "top_header.cfm" {
		t.Errorf("relative cfinclude: want top_header.cfm, got %q", pageEdits[0].NewText)
	}

	if pageEdits[1].NewText != "/views/top_header.cfm" {
		t.Errorf("root-relative cfinclude: want /views/top_header.cfm, got %q", pageEdits[1].NewText)
	}
}

func TestRenameComponentCodeOnly(t *testing.T) {
	const src = `component extends="models.User" {
		function run() {
			msg = "Use new models.User()";
			payload.component = "models.User";
			// new models.User()
			/* createObject("component", "models.User"); */
			return new models.User();
		}
	}`

	edits := findComponentPathEdits(src, userToAccount)
	if len(edits) != 2 || edits[0].Range.Start.Line != 0 || edits[1].Range.Start.Line != 6 {
		t.Fatalf("expected only extends and new, got %+v", edits)
	}
}

func TestRenameComponentIndependentRoots(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	s := newTestServer()

	s.WorkspaceFolders = []string{a, b}
	for _, root := range s.WorkspaceFolders {
		if err := os.Mkdir(filepath.Join(root, "models"), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(root, "models", "User.cfc"), []byte("component {}"), 0o600); err != nil {
			t.Fatal(err)
		}

		s.documents[cfpath.ToURI(filepath.Join(root, "Caller.cfc"))] = "component {function f(){ return new models.User(); }}"
	}

	params := protocol.RenameFilesParams{Files: []protocol.FileRename{{
		OldURI: string(cfpath.ToURI(filepath.Join(a, "models", "User.cfc"))),
		NewURI: string(cfpath.ToURI(filepath.Join(a, "models", "Account.cfc"))),
	}}}

	result, err := s.handleWillRenameFiles(context.Background(), mustMarshal(params))
	if err != nil {
		t.Fatal(err)
	}

	w, ok := result.(*protocol.WorkspaceEdit)
	if !ok {
		t.Fatalf("unexpected rename result %T", result)
	}

	if w == nil || len(w.Changes) != 1 || len(w.Changes[cfpath.ToURI(filepath.Join(a, "Caller.cfc"))]) != 1 {
		t.Fatalf("expected only A to change, got %+v", w)
	}
}

func TestRenameRelativeIncludes(t *testing.T) {
	dir := t.TempDir()

	for _, tc := range []struct {
		caller, target bool
		want           string
	}{
		{true, true, ""},
		{true, false, "../../old/header.cfm"},
		{false, true, "../new/sub/header.cfm"},
	} {
		s := newTestServer()
		s.WorkspaceFolders = []string{dir}
		u := cfpath.ToURI(filepath.Join(dir, "old", "index.cfm"))
		s.documents[u] = `<cfinclude template="header.cfm">
<cfscript>include "header.cfm";</cfscript>
<!--- <cfinclude template="header.cfm"> --->`

		var params protocol.RenameFilesParams

		for file, move := range map[string]bool{"index.cfm": tc.caller, "header.cfm": tc.target} {
			if move {
				params.Files = append(params.Files, protocol.FileRename{OldURI: string(cfpath.ToURI(filepath.Join(dir, "old", file))), NewURI: string(cfpath.ToURI(filepath.Join(dir, "new", "sub", file)))})
			}
		}

		result, err := s.handleWillRenameFiles(context.Background(), mustMarshal(params))
		if err != nil {
			t.Fatal(err)
		}

		w, ok := result.(*protocol.WorkspaceEdit)
		if !ok {
			t.Fatalf("unexpected rename result %T", result)
		}

		if tc.want == "" {
			if w != nil {
				t.Errorf("siblings should stay unchanged: %+v", w)
			}

			continue
		}

		if w == nil || len(w.Changes[u]) != 2 || w.Changes[u][0].NewText != tc.want || w.Changes[u][1].NewText != tc.want {
			t.Errorf("want two edits to %s, got %+v", tc.want, w)
		}
	}
}

func TestRenameTagReferences(t *testing.T) {
	const src = `<cfcomponent implements="Other, models.User">
<cfinvoke
 component="models.User" method="get">
<cfset x = createObject("component", "models.User")>
<cfset s = "new models.User()">
<cfset payload.extends = "models.User">
</cfcomponent>`

	edits := findComponentPathEdits(src, userToAccount)
	if len(edits) != 3 || edits[0].Range.Start.Line != 0 || edits[1].Range.Start.Line != 2 || edits[2].Range.Start.Line != 3 {
		t.Fatalf("expected implements, cfinvoke and createObject, got %+v", edits)
	}
}

func TestRenameNestedWorkspace(t *testing.T) {
	parent := t.TempDir()
	app := filepath.Join(parent, "app")

	if err := os.MkdirAll(filepath.Join(app, "models"), 0o750); err != nil {
		t.Fatal(err)
	}

	old := filepath.Join(app, "models", "User.cfc")
	if err := os.WriteFile(old, []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, roots := range [][]string{{parent, app}, {app, parent}} {
		s := newTestServer()
		s.WorkspaceFolders = roots
		u := cfpath.ToURI(filepath.Join(app, "Caller.cfc"))
		s.documents[u] = "component { function f(){ return new models.User(); } }"
		params := protocol.RenameFilesParams{Files: []protocol.FileRename{{
			OldURI: string(cfpath.ToURI(old)),
			NewURI: string(cfpath.ToURI(filepath.Join(app, "models", "Account.cfc"))),
		}}}

		result, err := s.handleWillRenameFiles(context.Background(), mustMarshal(params))
		if err != nil {
			t.Fatal(err)
		}

		w, ok := result.(*protocol.WorkspaceEdit)
		if !ok || w == nil || len(w.Changes[u]) != 1 || w.Changes[u][0].NewText != "models.Account" {
			t.Errorf("roots %v got %+v", roots, w)
		}
	}
}

func TestRenameOnlyStaticIncludes(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "old", "index.cfm")
	moves := &pathMoves{files: map[string]string{strings.ToLower(file): filepath.Join(root, "new", "index.cfm")}}

	for _, src := range []string{
		`<cfscript>include "header.cfm" & suffix;</cfscript>`,
		`<cfscript>cfinclude(template="header.cfm".replace("header","footer"));</cfscript>`,
		`<cfscript>cfinclude(template="header.cfm" /* join */
			& suffix);</cfscript>`,
		`<cfinclude template="a
b.cfm">`,
	} {
		edits := findIncludePathEdits(src+"\n"+`<cfinclude template="header.cfm">`, file, []string{root}, moves, func(string, string) string { return "" })
		if len(edits) != 1 || edits[0].NewText != "../old/header.cfm" || edits[0].Range.Start.Line == 0 {
			t.Errorf("%s: expected only the final literal, got %+v", src, edits)
		}
	}
}

// TestWillRenameFilesInAFileWithAByteOrderMark: an editor's columns do not
// count the mark, so an edit that did replaced one character too far along.
func TestWillRenameFilesInAFileWithAByteOrderMark(t *testing.T) {
	const src = `component extends="models.User" {}`

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "models"), 0o750); err != nil {
		t.Fatal(err)
	}

	oldCFC := filepath.Join(dir, "models", "User.cfc")
	kid := filepath.Join(dir, "Kid.cfc")

	for path, text := range map[string]string{oldCFC: "component {}", kid: "\ufeff" + src} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}

	s.clientDocChanges = false

	res, err := s.handleWillRenameFiles(context.Background(), mustMarshal(protocol.RenameFilesParams{Files: []protocol.FileRename{{
		OldURI: string(cfpath.ToURI(oldCFC)), NewURI: string(cfpath.ToURI(filepath.Join(dir, "models", "Account.cfc"))),
	}}}))

	edit, ok := res.(*protocol.WorkspaceEdit)
	if err != nil || !ok || edit == nil {
		t.Fatalf("handleWillRenameFiles = %#v, %v", res, err)
	}

	edits := edit.Changes[cfpath.ToURI(kid)]
	if len(edits) != 1 {
		t.Fatalf("got %d edits, want 1", len(edits))
	}

	if got := src[edits[0].Range.Start.Character:edits[0].Range.End.Character]; got != "models.User" {
		t.Errorf("the edit replaces %q, want models.User", got)
	}
}

func userToAccount(name string) string {
	if name == "models.User" {
		return "models.Account"
	}

	return ""
}

// TestWillRenameFilesUpdatesEveryWayToNameAComponent: only names written from
// the workspace root were updated, so renaming a component broke the ones in
// its own folder and those that name it through a mapping, and moving one broke
// what it named beside itself.
// Renaming a component left its old name in these, which then named nothing.
func TestWillRenameFilesUpdatesRelationshipsAndCalls(t *testing.T) {
	src := `component persistent="true" { property name="u" fieldtype="many-to-one" cfc="User"; function f() { User::make(); models.User::make(); ` +
		`createObject( "models.User" ); createObject( type="component", component="models.User" ); invoke( "models.User", "f" ); ` +
		`invoke component="models.User" method="f"; cfinvoke( component = "models.User", method = "f" ); getComponentMetadata( "models.User" ); f( component = "models.User" ); } }`

	s, post, _ := calledWorkspace(t, [][2]string{{"models/Post.cfc", src}, {"models/User.cfc", "component {}"}})
	at := func(name string) string { return strings.Replace(string(post), "Post", name, 1) }

	result, err := s.handleWillRenameFiles(context.Background(), mustMarshal(protocol.RenameFilesParams{Files: []protocol.FileRename{{OldURI: at("User"), NewURI: at("Account")}}}))
	if err != nil {
		t.Fatal(err)
	}

	w, ok := result.(*protocol.WorkspaceEdit)
	if !ok || w == nil {
		t.Fatalf("no edit: %+v", result)
	}

	got := src
	for _, e := range slices.Backward(w.Changes[post]) {
		got = got[:e.Range.Start.Character] + e.NewText + got[e.Range.End.Character:]
	}

	// The last is an argument of f, whatever f does with it.
	want := strings.Replace(strings.ReplaceAll(src, "User", "Account"), `f( component = "models.Account" )`, `f( component = "models.User" )`, 1)
	if got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

func TestWillRenameFilesUpdatesEveryWayToNameAComponent(t *testing.T) {
	files := map[string]string{
		"models/User.cfc":     `component extends="Base" { function f(){ return new Address(); } }`,
		"models/Base.cfc":     `component {}`,
		"models/Address.cfc":  `component extends="models.Base" {}`,
		"models/sub/Deep.cfc": `component extends="models.User" {}`,
		"index.cfm":           `<cfset u = new models.User()><cfset a = new acme.Address()>`,
		"typed.cfc":           `component { property acme.Address a; Any function f( required acme.Address a ) {} }`,
	}

	for _, c := range []struct {
		name  string
		moves map[string]string
		want  map[string]string // file: its text afterwards
	}{
		{"renamed where it is", map[string]string{"models/Address.cfc": "models/Place.cfc"}, map[string]string{
			"models/User.cfc": `component extends="Base" { function f(){ return new Place(); } }`,
			"index.cfm":       `<cfset u = new models.User()><cfset a = new acme.Place()>`,
			"typed.cfc":       `component { property acme.Place a; Any function f( required acme.Place a ) {} }`,
		}},
		{"moved below", map[string]string{"models/Address.cfc": "models/sub/Place.cfc"}, map[string]string{
			"models/User.cfc": `component extends="Base" { function f(){ return new sub.Place(); } }`,
			"index.cfm":       `<cfset u = new models.User()><cfset a = new acme.sub.Place()>`,
			"typed.cfc":       `component { property acme.sub.Place a; Any function f( required acme.sub.Place a ) {} }`,
		}},
		{"moved elsewhere", map[string]string{"models/User.cfc": "people/User.cfc"}, map[string]string{
			"models/User.cfc":     `component extends="models.Base" { function f(){ return new models.Address(); } }`,
			"models/sub/Deep.cfc": `component extends="people.User" {}`,
			"index.cfm":           `<cfset u = new people.User()><cfset a = new acme.Address()>`,
		}},
		{"moved together", map[string]string{"models/User.cfc": "people/User.cfc", "models/Base.cfc": "people/Base.cfc", "models/Address.cfc": "people/Address.cfc"}, map[string]string{
			"models/Address.cfc":  `component extends="people.Base" {}`,
			"models/sub/Deep.cfc": `component extends="people.User" {}`,
			"index.cfm":           `<cfset u = new people.User()><cfset a = new people.Address()>`,
			"typed.cfc":           `component { property people.Address a; Any function f( required people.Address a ) {} }`,
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			s := newTestServer()
			s.WorkspaceFolders = []string{root}
			s.Mappings = map[string]string{"acme": filepath.Join(root, "models")}

			for name, text := range files {
				p := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			var params protocol.RenameFilesParams
			for from, to := range c.moves {
				params.Files = append(params.Files, protocol.FileRename{OldURI: string(cfpath.ToURI(filepath.Join(root, from))), NewURI: string(cfpath.ToURI(filepath.Join(root, to)))})
			}

			result, err := s.handleWillRenameFiles(context.Background(), mustMarshal(params))
			if err != nil {
				t.Fatal(err)
			}

			w, ok := result.(*protocol.WorkspaceEdit)
			if !ok || w == nil {
				t.Fatalf("no edit: %+v", result)
			}

			for name, text := range files {
				want := c.want[name]
				if want == "" {
					want = text
				}

				got := text

				edits := w.Changes[cfpath.ToURI(filepath.Join(root, filepath.FromSlash(name)))]
				for _, e := range slices.Backward(edits) {
					got = got[:e.Range.Start.Character] + e.NewText + got[e.Range.End.Character:]
				}

				if got != want {
					t.Errorf("%s:\n got %s\nwant %s", name, got, want)
				}
			}
		})
	}
}
