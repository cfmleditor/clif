package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustMap(t *testing.T, v any) map[string]any {
	t.Helper()

	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T (%#v)", v, v)
	}

	return m
}

func TestMCPOutline(t *testing.T) {
	root := t.TempDir()
	cfc := filepath.Join(root, "User.cfc")

	content := strings.Join([]string{
		`component extends="BaseEntity" accessors="true" {`,
		`	property name="email" type="string";`,
		`	public string function getName(required numeric id, boolean upper=false) {`,
		`		return "";`,
		`	}`,
		`}`,
	}, "\n")

	if err := os.WriteFile(cfc, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := mcpOutline(root, cfc)
	if err != nil {
		t.Fatalf("mcpOutline error: %v", err)
	}

	m := mustMap(t, res)
	if m["extends"] != "BaseEntity" {
		t.Errorf("extends = %v, want BaseEntity", m["extends"])
	}

	if acc, _ := m["accessors"].(bool); !acc {
		t.Errorf("accessors = %v, want true", m["accessors"])
	}

	props, ok := m["properties"].([]outlineProp)
	if !ok || len(props) != 1 || props[0].Name != "email" || props[0].Line != 2 {
		t.Errorf("properties = %+v", m["properties"])
	}

	funcs, ok := m["functions"].([]outlineFunc)
	if !ok {
		t.Fatalf("functions = %T", m["functions"])
	}

	foundGetName := false

	for _, fn := range funcs {
		if fn.Name == "getName" {
			foundGetName = true

			if fn.Line != 3 || fn.ReturnType != "string" || len(fn.Arguments) != 2 {
				t.Errorf("getName = %+v", fn)
			}
		}
	}

	if !foundGetName {
		t.Errorf("getName not found in %+v", funcs)
	}
}

func TestMCPTypeHierarchyAndWorkspaceRefresh(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "Base.cfc")
	child := filepath.Join(root, "Child.cfc")

	if err := os.WriteFile(base, []byte("component {\n\tfunction rootMethod() {}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(child, []byte("component extends=\"Base\" {\n\tfunction childMethod() {}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ws := newMCPWorkspace(root)

	res, err := mcpTypeHierarchy(ws, root, child)
	if err != nil {
		t.Fatalf("mcpTypeHierarchy(child) error: %v", err)
	}

	m := mustMap(t, res)

	supers, ok := m["supertypes"].([]hierarchyNode)
	if !ok || len(supers) != 1 || supers[0].File != base {
		t.Fatalf("supertypes = %+v, want [%s]", m["supertypes"], base)
	}

	// Add a new sibling subtype on disk AFTER initial indexing — workspace cache
	// must pick it up incrementally on the next call.
	sibling := filepath.Join(root, "Sibling.cfc")
	if err := os.WriteFile(sibling, []byte("component extends=\"Base\" {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(sibling, future, future)

	baseRes, err := mcpTypeHierarchy(ws, root, base)
	if err != nil {
		t.Fatalf("mcpTypeHierarchy(base) error: %v", err)
	}

	bm := mustMap(t, baseRes)

	subs, ok := bm["subtypes"].([]hierarchyNode)
	if !ok || len(subs) != 2 {
		t.Fatalf("subtypes of Base after adding Sibling = %+v, want 2", bm["subtypes"])
	}
}

func TestMCPLookupDocs(t *testing.T) {
	// Exact function lookup.
	fnRes, err := mcpLookupDocs("arrayMap", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}

	if found, _ := mustMap(t, fnRes)["found"].(bool); !found {
		t.Fatalf("expected arrayMap to be found, got %+v", fnRes)
	}

	// Exact tag lookup.
	tagRes, err := mcpLookupDocs("cfquery", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}

	if found, _ := mustMap(t, tagRes)["found"].(bool); !found {
		t.Fatalf("expected cfquery to be found, got %+v", tagRes)
	}

	// Exact type.member lookup.
	memRes, err := mcpLookupDocs("array.map", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}

	if found, _ := mustMap(t, memRes)["found"].(bool); !found {
		t.Fatalf("expected array.map to be found, got %+v", memRes)
	}

	// Substring search.
	searchRes, err := mcpLookupDocs("", "array", "function", 5)
	if err != nil {
		t.Fatal(err)
	}

	sm := mustMap(t, searchRes)

	cnt, ok := sm["count"].(int)
	if !ok || cnt == 0 {
		t.Fatalf("expected non-empty search results for 'array', got %+v", sm)
	}
}

func TestMCPCheckStructure(t *testing.T) {
	root := t.TempDir()
	bad := filepath.Join(root, "bad.cfc")

	content := strings.Join([]string{
		`<cfcomponent>`,
		`	<cffunction name="dup">`,
		`		<cfargument name="id">`,
		`		<cfargument name="id">`,
		`		<cfif true>`,
		`	</cffunction>`,
		`</cfcomponent>`,
	}, "\n")

	if err := os.WriteFile(bad, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := mcpCheckStructure(root, []string{bad}, 50)
	if err != nil {
		t.Fatalf("mcpCheckStructure error: %v", err)
	}

	m := mustMap(t, res)

	probs, ok := m["problems"].([]structureProblem)
	if !ok || len(probs) < 2 {
		t.Fatalf("expected at least 2 structure problems (unclosed cfif + duplicate arg), got %+v", m["problems"])
	}
}

func TestMCPResolveRouteUnconfigured(t *testing.T) {
	root := t.TempDir()
	ws := newMCPWorkspace(root)

	res, err := mcpResolveRoute(ws, root, "admin.users.edit", "")
	if err != nil {
		t.Fatalf("mcpResolveRoute error: %v", err)
	}

	m := mustMap(t, res)
	if configured, ok := m["configured"].(bool); !ok || configured {
		t.Fatalf("expected configured=false without .clif.json routes, got %+v", m)
	}
}

func TestMCPCheckFormatReadOnly(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "ugly.cfm")
	orig := "<CFSET   x=1>\n"

	if err := os.WriteFile(file, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := mcpCheckFormat(root, []string{file}, true, 10)
	if err != nil {
		t.Fatalf("mcpCheckFormat error: %v", err)
	}

	m := mustMap(t, res)
	if m["needsFormatting"] != 1 {
		t.Fatalf("needsFormatting = %v, want 1 (%+v)", m["needsFormatting"], m)
	}

	entries, ok := m["files"].([]formatCheckEntry)
	if !ok || len(entries) != 1 || entries[0].Diff == "" {
		t.Fatalf("expected non-empty diff preview, got %+v", m["files"])
	}

	// Verify read-only: file on disk must be untouched.
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	if string(after) != orig {
		t.Fatalf("check_format modified file on disk: got %q, want %q", string(after), orig)
	}
}

func TestMCPLiveExploreAndSnippet(t *testing.T) {
	root := t.TempDir()
	svc := filepath.Join(root, "Svc.cfc")
	content := strings.Join([]string{
		`component {`,
		`	public string function greet(required string who) {`,
		`		return "hi " & who;`,
		`	}`,
		`}`,
	}, "\n")

	if err := os.WriteFile(svc, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	ws := newMCPWorkspace(root)

	// Explore by file name.
	fileRes, err := mcpLiveExplore(ws, root, "Svc.cfc", true)
	if err != nil {
		t.Fatalf("mcpLiveExplore(file) error: %v", err)
	}

	fm := mustMap(t, fileRes)
	if fm["mode"] != "live-file" {
		t.Errorf("mode = %v, want live-file", fm["mode"])
	}

	if src, _ := fm["source"].(string); !strings.Contains(src, "   2: \tpublic string function greet") {
		t.Errorf("unexpected file snippet: %q", src)
	}

	// Explore by symbol name.
	symRes, err := mcpLiveExplore(ws, root, "greet", true)
	if err != nil {
		t.Fatalf("mcpLiveExplore(symbol) error: %v", err)
	}

	sm := mustMap(t, symRes)
	if sm["mode"] != "live-symbol" {
		t.Errorf("mode = %v, want live-symbol", sm["mode"])
	}

	defs, ok := sm["definitions"].([]map[string]any)
	if !ok || len(defs) != 1 || defs[0]["name"] != "greet" {
		t.Fatalf("definitions = %+v, want 1 greet definition", sm["definitions"])
	}
}

func TestMCPAllowedToolsFlagAndEnv(t *testing.T) {
	t.Setenv("CLIF_MCP_TOOLS", "explore,lookup_docs")

	gotEnv := mcpAllowedTools("")
	if len(gotEnv) != 2 || gotEnv[0] != "explore" || gotEnv[1] != "lookup_docs" {
		t.Fatalf("mcpAllowedTools(env) = %v", gotEnv)
	}

	gotSlim := mcpAllowedTools("slim")
	if len(gotSlim) != 3 || gotSlim[0] != "explore" {
		t.Fatalf("mcpAllowedTools(slim) = %v", gotSlim)
	}
}

// A component's name is not a function's: explore answered it with nothing.
func TestMCPExploreFindsAComponentByName(t *testing.T) {
	root := t.TempDir()

	for name, text := range map[string]string{
		"models/Svc.cfc": "component {\n\tfunction greet() {}\n}\n",
		"Page.cfc":       "component extends=\"models.Svc\" {}\n",
		"a/Twin.cfc":     "component {}\n",
		"b/Twin.cfc":     "component {}\n",
	} {
		writeTestFile(t, filepath.Join(root, name), text)
	}

	ws := newMCPWorkspace(root)

	for _, query := range []string{"svc", "models.Svc"} {
		res, err := mcpLiveExplore(ws, root, query, false)
		if err != nil {
			t.Fatal(err)
		}

		m := mustMap(t, res)
		if m["mode"] != "live-file" || !strings.HasSuffix(fmt.Sprint(mustMap(t, m["outline"])["file"]), "Svc.cfc") {
			t.Errorf("%s: got %v, want Svc.cfc's outline", query, m)
		}

		if got := mustMap(t, m["references"])["total"]; got != 1 {
			t.Errorf("%s: %v references, want the one component extending it", query, got)
		}
	}

	res, err := mcpLiveExplore(ws, root, "Twin", false)
	if err != nil {
		t.Fatal(err)
	}

	if got, _ := mustMap(t, res)["components"].([]string); len(got) != 2 {
		t.Errorf("Twin: components = %v, want both", got)
	}
}

// Without workspacePaths the session's index is the root, and a directory
// asked for was ignored: every call in the root was reported.
func TestMCPUnresolvedKeepsToTheDirectoryAskedFor(t *testing.T) {
	root := t.TempDir()
	call := "component {\n\tfunction run() { return missingObj.doThing(); }\n}\n"
	writeTestFile(t, filepath.Join(root, "a", "A.cfc"), call)
	writeTestFile(t, filepath.Join(root, "b", "B.cfc"), call)
	writeTestFile(t, filepath.Join(root, "none", "readme.txt"), "x")

	ws := newMCPWorkspace(root)

	for dir, want := range map[string]int{"a": 1, ".": 2, "none": 0} {
		res, err := mcpUnresolvedWithWorkspace(ws, root, []string{filepath.Join(root, dir)}, false, 10)
		if err != nil {
			t.Fatal(err)
		}

		if got := mustMap(t, res)["total"]; got != want {
			t.Errorf("%s: %v calls, want %d", dir, got, want)
		}
	}
}

func TestLineDiffFollowsJoinedLines(t *testing.T) {
	got := lineDiff("a\nb\nc\nd\ne", "a\nb c\nd\ne", 10)
	if want := "L2 - b\nL3 - c\nL2 + b c\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	if got := lineDiff("a\nb", "x\ny", 3); got != "L1 - a\nL2 - b\nL1 + x\n... (diff truncated)\n" {
		t.Errorf("capped: got %q", got)
	}

	long := strings.Repeat("same\n", 10*diffWindow)
	if got := lineDiff("old\n"+long, "new\nadded\n"+long, 10); got != "L1 - old\nL1 + new\nL2 + added\n" {
		t.Errorf("past the window: got %q", got)
	}
}

func TestMCPLookupDocsRefusesAnUnknownKind(t *testing.T) {
	if _, err := mcpLookupDocs("", "hash", "bogus", 5); err == nil {
		t.Error("an unknown kind answered as though nothing matched")
	}
}

// clif's bundled framework API is indexed under a path no file has.
func TestMCPNamesNoBundledFile(t *testing.T) {
	root := t.TempDir()

	writeTestFile(t, filepath.Join(root, ".clif.json"), `{"workspaceName": "w", "frameworks": ["testbox"]}`)
	writeTestFile(t, filepath.Join(root, "tests", "Spec.cfc"), "component extends=\"testbox.system.BaseSpec\" {\n\tfunction run() { expect( 1 ).toBe( 1 ); }\n}\n")

	ws := newMCPWorkspace(root)

	for _, query := range []string{"expect", "testbox.system.BaseSpec"} {
		res, err := mcpLiveExplore(ws, root, query, false)
		if err != nil {
			t.Fatal(err)
		}

		if m := mustMap(t, res); strings.Contains(fmt.Sprint(m["definitions"], m["components"], m["outline"]), "__cfmleditor") {
			t.Errorf("explore %s names a file that is not there: %v", query, m)
		}
	}

	res, err := mcpTypeHierarchy(ws, root, filepath.Join(root, "tests", "Spec.cfc"))
	if err != nil {
		t.Fatal(err)
	}

	if got := fmt.Sprint(mustMap(t, res)["supertypes"]); !strings.Contains(got, "BaseSpec") || strings.Contains(got, "__cfmleditor") {
		t.Errorf("supertypes = %s, want BaseSpec and no made-up file", got)
	}
}
