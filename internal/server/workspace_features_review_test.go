package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// reviewProject is a server over files, by slash-separated path, indexed.
func reviewProject(t *testing.T, files map[string]string) (s *Server, dir string) {
	t.Helper()

	dir = t.TempDir()

	for name, text := range files {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s = newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.stubCacheDir = filepath.Join(t.TempDir(), "stubs")
	s.indexWorkspace()

	return s, dir
}

// renamed is what each file of the project says after from is renamed to.
func renamed(t *testing.T, s *Server, dir, from, to string) map[string]string {
	t.Helper()

	res, err := s.handleWillRenameFiles(context.Background(), mustMarshal(protocol.RenameFilesParams{Files: []protocol.FileRename{{
		OldURI: string(cfpath.ToURI(filepath.Join(dir, filepath.FromSlash(from)))),
		NewURI: string(cfpath.ToURI(filepath.Join(dir, filepath.FromSlash(to)))),
	}}}))
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]string{}

	edit, _ := res.(*protocol.WorkspaceEdit)
	if edit == nil {
		return out
	}

	for u, edits := range edit.Changes {
		file := cfpath.FromURI(string(u))

		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		text := string(raw)
		lines := parser.NewLineTable(text)

		for _, e := range slices.Backward(edits) {
			text = text[:positionToByteOffset(string(raw), lines, e.Range.Start)] + e.NewText + text[positionToByteOffset(string(raw), lines, e.Range.End):]
		}

		rel, _ := cfpath.Under(file, dir)
		out[rel] = text
	}

	return out
}

func expectFiles(t *testing.T, got, want map[string]string) {
	t.Helper()

	for file, text := range want {
		if got[file] != text {
			t.Errorf("%s:\n got %q\nwant %q", file, got[file], text)
		}
	}

	for file := range got {
		if _, ok := want[file]; !ok {
			t.Errorf("%s was changed to %q", file, got[file])
		}
	}
}

func TestRenamingAFolderUpdatesWhatNamesItsFiles(t *testing.T) {
	s, dir := reviewProject(t, map[string]string{
		"models/User.cfc":     `component extends="Base" { function f() { include "../inc/a.cfm"; include "part.cfm"; include "text.inc"; } }`,
		"models/Base.cfc":     `component {}`,
		"models/part.cfm":     `x`,
		"models/text.inc":     `x`,
		"inc/a.cfm":           `<cfinclude template="../models/part.cfm"><cfinclude template="/models/part.cfm">`,
		"inc/other.cfm":       `<cfset x = new models2.User()>`,
		"Main.cfc":            `component { function f() { return new models.User(); } }`,
		"images/untouched.js": `x`,
	})

	expectFiles(t, renamed(t, s, dir, "models", "domain/core"), map[string]string{
		"models/User.cfc": `component extends="Base" { function f() { include "../../inc/a.cfm"; include "part.cfm"; include "text.inc"; } }`,
		"inc/a.cfm":       `<cfinclude template="../domain/core/part.cfm"><cfinclude template="/domain/core/part.cfm">`,
		"Main.cfc":        `component { function f() { return new domain.core.User(); } }`,
	})

	if got := renamed(t, s, dir, "images", "pictures"); len(got) != 0 {
		t.Errorf("a folder with no CFML in it changed %v", got)
	}

	ops := s.capabilities().Workspace.FileOperations.WillRename.Filters
	if !slices.ContainsFunc(ops, func(f protocol.FileOperationFilter) bool {
		return f.Pattern.Matches == protocol.FileOperationPatternKindFolder
	}) {
		t.Error("folders are not asked for")
	}
}

func TestMovingAFileWritesNamesThatWork(t *testing.T) {
	s, dir := reviewProject(t, map[string]string{
		"models/User.cfc":          `component {}`,
		"starter-app/readme.cfm":   `x`,
		"v1.2/readme.cfm":          `x`,
		"Main.cfc":                 `component { function f() { a = new models.User(); b = createObject( "component", "models.User" ); } }`,
		"commands/base.cfc":        `component {}`,
		"commands/db/run.cfc":      `component extends="../base" {}`,
		"commands/base/readme.cfm": `x`,
	})

	// An unquoted name cannot hold a dash, and no dotted name a folder's dot.
	expectFiles(t, renamed(t, s, dir, "models/User.cfc", "starter-app/User.cfc"), map[string]string{
		"Main.cfc": `component { function f() { a = new models.User(); b = createObject( "component", "starter-app.User" ); } }`,
	})
	expectFiles(t, renamed(t, s, dir, "models/User.cfc", "v1.2/User.cfc"), map[string]string{})

	expectFiles(t, renamed(t, s, dir, "commands/base.cfc", "commands/shared/Command.cfc"), map[string]string{
		"commands/db/run.cfc": `component extends="../shared/Command" {}`,
	})
	expectFiles(t, renamed(t, s, dir, "commands/db/run.cfc", "commands/run.cfc"), map[string]string{
		"commands/db/run.cfc": `component extends="./base" {}`,
	})
}

func TestMovedIncludesFollowMappings(t *testing.T) {
	s, dir := reviewProject(t, map[string]string{
		"src/lib/head.cfm": `x`,
		"page.cfm":         `<cfinclude template="/lib/head.cfm"><cfinclude template="/lib/Head.cfm">`,
	})
	s.Mappings = map[string]string{"lib": filepath.Join(dir, "src", "lib")}

	if got := renamed(t, s, dir, "src/lib/head.cfm", "src/lib/parts/top.cfm")["page.cfm"]; !strings.HasPrefix(got, `<cfinclude template="/lib/parts/top.cfm">`) {
		t.Errorf("through a mapping: %q", got)
	}

	// The mapping names the folder: it, not the page, is what has to change.
	expectFiles(t, renamed(t, s, dir, "src/lib", "src/library"), map[string]string{})
}

// `extends="../base"` was recorded under the name "../base", so nothing that
// asks for a component's subtypes found it.
func TestSubtypesNamedByAPath(t *testing.T) {
	s, dir := reviewProject(t, map[string]string{
		"commands/base.cfc":       `component { function run() {} }`,
		"commands/db/create.cfc":  `component extends="../base" { function run() {} }`,
		"commands/IBase.cfc":      `component implements="IRun" {}`,
		"commands/IRun.cfc":       `interface { function run(); }`,
		"commands/uses_iface.cfc": `component hint="an interface to it" {}`,
	})

	base := cfpath.ToURI(filepath.Join(dir, "commands", "base.cfc"))

	res, err := s.handleTypeHierarchySubtypes(context.Background(), mustMarshal(map[string]any{"item": protocol.TypeHierarchyItem{Name: "base", URI: base}}))
	if err != nil {
		t.Fatal(err)
	}

	items, _ := res.([]protocol.TypeHierarchyItem)
	if len(items) != 1 || items[0].Name != "create" {
		t.Errorf("subtypes = %+v, want create", items)
	}

	for name, want := range map[string]protocol.SymbolKind{
		"IBase": protocol.SymbolKindClass, "IRun": protocol.SymbolKindInterface, "uses_iface": protocol.SymbolKindClass,
	} {
		if item, _ := s.typeHierarchyItemForFile(filepath.Join(dir, "commands", name+".cfc")); item.Kind != want {
			t.Errorf("%s is shown as kind %v, want %v", name, item.Kind, want)
		}
	}
}

func hierarchyAt(t *testing.T, s *Server, docURI uri.URI, src, at string) protocol.CallHierarchyItem {
	t.Helper()

	line, char := parser.PositionAt(src, strings.Index(src, at))

	res, err := s.handlePrepareCallHierarchy(context.Background(), mustMarshal(map[string]any{
		"textDocument": map[string]any{"uri": docURI}, "position": map[string]int{"line": line, "character": char},
	}))
	if err != nil {
		t.Fatal(err)
	}

	items, _ := res.([]protocol.CallHierarchyItem)
	if len(items) != 1 {
		t.Fatalf("at %q: %+v", at, items)
	}

	return items[0]
}

func TestCallHierarchyIsOfTheCallNotTheWord(t *testing.T) {
	src := `component extends="Base" {
	function init() { return this; }
	function other() {
		// totals from the cache
		var version = 1;
		buffer = createObject( "java", "java.lang.StringBuilder" ).init( "" );
		return inherited();
	}
}
`
	s, dir := reviewProject(t, map[string]string{
		"A.cfc":    src,
		"Base.cfc": `component { function inherited() {} }`,
		"Lib.cfc":  `component { function from() {} function version() {} }`,
	})
	docURI := cfpath.ToURI(filepath.Join(dir, "A.cfc"))
	openDoc(t, s, docURI, src)

	for at, want := range map[string]string{"from the": "other", "version =": "other", "inherited()": "inherited", "init()": "init"} {
		if got := hierarchyAt(t, s, docURI, src, at).Name; got != want {
			t.Errorf("at %q: %s, want %s", at, got, want)
		}
	}

	res, err := s.handleCallHierarchyOutgoingCalls(context.Background(), mustMarshal(map[string]any{"item": hierarchyAt(t, s, docURI, src, "other()")}))
	if err != nil {
		t.Fatal(err)
	}

	calls, _ := res.([]protocol.CallHierarchyOutgoingCall)
	for i := range calls {
		if calls[i].To.Name == "init" && calls[i].To.URI == docURI {
			t.Error("a Java object's init() is listed as this component's own")
		}
	}
}

// A framework's bundled function was listed under a path no editor can open.
func TestHierarchiesOpenFrameworkStubs(t *testing.T) {
	src := "component extends=\"coldbox.system.EventHandler\" {\n\tfunction f() { relocate( \"x\" ); }\n}\n"

	for _, content := range []bool{false, true} {
		s, dir := reviewProject(t, map[string]string{"handlers/Main.cfc": src})
		s.stubContent = content
		s.applyConfig(config.Resolve(&config.JSON{Frameworks: []string{"coldbox"}}, dir))
		s.WorkspaceFolders = []string{dir}

		docURI := cfpath.ToURI(filepath.Join(dir, "handlers", "Main.cfc"))
		openDoc(t, s, docURI, src)

		item := hierarchyAt(t, s, docURI, src, "relocate(")

		parent, err := s.handleTypeHierarchySupertypes(context.Background(), mustMarshal(map[string]any{"item": protocol.TypeHierarchyItem{Name: "Main", URI: docURI}}))
		if err != nil {
			t.Fatal(err)
		}

		parents, _ := parent.([]protocol.TypeHierarchyItem)
		if len(parents) != 1 {
			t.Fatalf("supertypes = %+v", parents)
		}

		for _, u := range []uri.URI{item.URI, parents[0].URI} {
			if frameworkapi.IsStubURI(string(u)) || frameworkapi.IsContentURI(string(u)) != content {
				t.Errorf("content %v: %s", content, u)
			}

			if !frameworkapi.IsStub(s.shownFile(u)) {
				t.Errorf("%s does not come back as a stub: %s", u, s.shownFile(u))
			}
		}

		in, err := s.handleCallHierarchyIncomingCalls(context.Background(), mustMarshal(map[string]any{"item": item}))
		if calls, _ := in.([]protocol.CallHierarchyIncomingCall); err != nil || len(calls) != 1 || calls[0].From.Name != "f" {
			t.Errorf("content %v: callers of the framework's relocate: %+v, %v", content, calls, err)
		}
	}
}

func TestDocBlockArgumentsPastABraceInADefault(t *testing.T) {
	for decl, want := range map[string][]string{
		"function f( a = '{\"x\":1}', b = 2 ) {":                        {"a", "b"},
		"public string function f( string a=\"^.{8,}$\", b ) x=\"y\" {": {"a", "b"},
		"function f( a = {}, b = [ {} ], c = g( 1 ) ) {":                {"a", "b", "c"},
		"function f( a, b": nil,
	} {
		if got := docFunctionArguments(decl + "\n\treturn 1;\n}\n"); !slices.Equal(got, want) && want != nil {
			t.Errorf("%s: %q, want %q", decl, got, want)
		}
	}
}
