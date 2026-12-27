package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// nestedProjects is a workspace whose own config knows nothing of the project
// inside it, and that project's config, which names its components by mapping.
func nestedProjects(t *testing.T) string {
	t.Helper()

	return writeProject(t, map[string]string{
		".clif.json":          `{"workspaceName":"root"}`,
		"lib/Base.cfc":        `component { function other(){} }`,
		"sub/.clif.json":      `{"workspaceName":"sub","mappings":{"/core":"shared"},"routes":{"functions":["go"],"controllers":[{"component":"core.${1}","method":"${2}"}]}}`,
		"sub/shared/Base.cfc": "component {\n\tfunction greet(){}\n\tprivate function hid(){}\n}",
		"sub/shared/Face.cfc": `interface { function run(); }`,
		"sub/app/Kid.cfc":     "component extends=\"core.Base\" implements=\"core.Face\" {\n\tfunction run(){ greet(); }\n}",
		"sub/app/Lost.cfc":    `component extends="gone.Base" {}`,
	})
}

func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()

	for name, src := range files {
		path := under(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

// under is the file a slash path names in root.
func under(root, name string) string {
	return filepath.Join(root, filepath.FromSlash(name))
}

// answer is a tool's answer as the assistant reads it.
func answer(t *testing.T, out any, err error) string {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}

	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestMCPTypeHierarchyReadsEachFilesOwnProject(t *testing.T) {
	root := nestedProjects(t)
	ws := newMCPWorkspace(root)

	out, err := mcpTypeHierarchy(ws, root, under(root, "sub/app/Kid.cfc"))
	if got := answer(t, out, err); !strings.Contains(got, `shared`) {
		t.Errorf("Kid's base has no file: %s", got)
	}

	out, err = mcpTypeHierarchy(ws, root, under(root, "sub/shared/Face.cfc"))
	if got := answer(t, out, err); !strings.Contains(got, `"name":"Kid"`) {
		t.Errorf("Face is implemented by Kid: %s", got)
	}

	// Another component called Base, which nothing extends.
	out, err = mcpTypeHierarchy(ws, root, under(root, "lib/Base.cfc"))
	if got := answer(t, out, err); !strings.Contains(got, `"subtypes":[]`) {
		t.Errorf("nothing extends lib/Base.cfc: %s", got)
	}

	// Lost's base is no component here, so not this one.
	out, err = mcpTypeHierarchy(ws, root, under(root, "sub/shared/Base.cfc"))
	if got := answer(t, out, err); !strings.Contains(got, `"name":"Kid"`) || strings.Contains(got, "Lost") {
		t.Errorf("Kid alone extends Base: %s", got)
	}
}

func TestReferencesReadEachFilesOwnProject(t *testing.T) {
	root := nestedProjects(t)

	out, err := mcpFindRefsWithWorkspace(newMCPWorkspace(root), root, "greet", []string{root}, 10)
	if got := answer(t, out, err); !strings.Contains(got, `"total":1`) || !strings.Contains(got, `"resolved":true`) {
		t.Errorf("Kid calls greet: %s", got)
	}

	files := []string{under(root, "sub/app/Kid.cfc"), under(root, "sub/shared/Base.cfc")}
	resolver, resolverFor := workspaceResolver([]string{root}, files)

	edges := depsForFile(files[0], resolverFor, resolver.Index, depsReader(resolverFor))
	if got := answer(t, edges, nil); !strings.Contains(got, "Base.cfc") {
		t.Errorf("Kid needs its base: %s", got)
	}
}

func TestMCPResolveRouteReadsTheFilesOwnProject(t *testing.T) {
	root := nestedProjects(t)

	out, err := mcpResolveRoute(newMCPWorkspace(root), root, "Base.greet", under(root, "sub/app/Kid.cfc"))
	if got := answer(t, out, err); !strings.Contains(got, `"configured":true`) || !strings.Contains(got, `"count":1`) {
		t.Errorf("the route is configured in sub: %s", got)
	}
}

// A project's settings were read once, so an edit to any but the workspace's
// own had no effect until the server was started again.
func TestMCPWorkspaceSeesANestedProjectsSettingsChange(t *testing.T) {
	root := nestedProjects(t)
	ws := newMCPWorkspace(root)
	explain := newWorkspaceExplainer(ws, root)
	kid, cfg := under(root, "sub/app/Kid.cfc"), under(root, "sub/.clif.json")

	resolves := func(want bool) {
		t.Helper()

		out, err := explain(kid, 2, "greet")
		if err != nil {
			t.Fatal(err)
		}

		if got := strings.Contains(out, "=> resolved"); got != want {
			t.Errorf("resolved = %v, want %v:\n%s", got, want, out)
		}
	}

	resolves(true)

	text, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(cfg, []byte(`{"workspaceName":"sub"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	resolves(false)

	if err := os.WriteFile(cfg, text, 0o600); err != nil {
		t.Fatal(err)
	}

	resolves(true)

	before := snapshotCFMLStamps("", root)

	if err := os.Chtimes(cfg, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	if changed := diffStamps(before, snapshotCFMLStamps("", root)); len(changed) != 1 {
		t.Errorf("the map watcher sees %v change, want sub's settings", changed)
	}
}

// One file that cannot be read used to be the whole answer, or was counted as
// checked.
func TestMCPToolsNameWhatTheyCouldNotRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}

	root := writeProject(t, map[string]string{
		".clif.json": `{"workspaceName":"root"}`,
		"a/page.cfm": "<cfif x>\n<cfset missing()>",
		"b/ok.cfm":   "",
	})

	if err := os.Symlink(filepath.Join(root, "nowhere.cfm"), under(root, "a/gone.cfm")); err != nil {
		t.Fatal(err)
	}

	ws := newMCPWorkspace(root)
	paths := []string{filepath.Join(root, "a")}

	out, err := mcpUnresolvedWithWorkspace(ws, root, paths, false, 10)
	if got := answer(t, out, err); !strings.Contains(got, `"filesUnread":1`) || !strings.Contains(got, `"filesScanned":1`) || !strings.Contains(got, `"call":"missing"`) {
		t.Errorf("find_unresolved_calls: %s", got)
	}

	out, err = mcpCheckStructure(root, paths, 10)
	if got := answer(t, out, err); !strings.Contains(got, `"filesUnread":1`) || !strings.Contains(got, `"filesChecked":1`) || !strings.Contains(got, "unclosed-tag") {
		t.Errorf("check_structure: %s", got)
	}

	lint := newMCPLinterWithWorkspace(ws, root)

	out, err = lint(paths, 10)
	if got := answer(t, out, err); !strings.Contains(got, `"filesUnread":1`) || !strings.Contains(got, `"filesLinted":1`) || !strings.Contains(got, `"rule":`) {
		t.Errorf("lint: %s", got)
	}

	// Nothing read at all is still an error.
	gone := []string{filepath.Join(root, "c")}
	if err := os.Mkdir(gone[0], 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(root, "nowhere.cfm"), filepath.Join(gone[0], "gone.cfm")); err != nil {
		t.Fatal(err)
	}

	if out, err := mcpCheckStructure(root, gone, 10); err == nil {
		t.Errorf("check_structure read nothing and answered %v", out)
	}

	if out, err := mcpUnresolvedWithWorkspace(ws, root, gone, false, 10); err == nil {
		t.Errorf("find_unresolved_calls read nothing and answered %v", out)
	}

	if out, err := lint(gone, 10); err == nil {
		t.Errorf("lint read nothing and answered %v", out)
	}
}

func TestMCPExploreFindsAMethodByItsComponent(t *testing.T) {
	root := nestedProjects(t)
	ws := newMCPWorkspace(root)

	for _, query := range []string{"Kid.run", "Kid.run()", "sub/app/Kid.cfc::run"} {
		out, err := mcpLiveExplore(ws, root, query, false)
		if got := answer(t, out, err); !strings.Contains(got, `"line":2`) || strings.Contains(got, "Face.cfc") {
			t.Errorf("%s: %s", query, got)
		}
	}
}

func TestMCPOutlineSaysWhatIsPrivateAndRefusesOtherFiles(t *testing.T) {
	root := nestedProjects(t)

	out, err := mcpOutline(root, under(root, "sub/shared/Base.cfc"))
	if got := answer(t, out, err); strings.Count(got, `"private":true`) != 1 {
		t.Errorf("hid alone is private: %s", got)
	}

	if out, err := mcpOutline(root, filepath.Join(root, ".clif.json")); err == nil {
		t.Errorf("a settings file has no outline, got %v", out)
	}
}

func TestMCPLookupDocsKeepsToTheKindAskedFor(t *testing.T) {
	for _, c := range []struct{ name, kind, want string }{
		{"log", "", "log"},
		{"log", "tag", "cflog"},
		{"<cfquery>", "", "cfquery"},
		{"</cfquery>", "", "cfquery"},
		{"arrayMap()", "", "arrayMap"},
		{"array.map", "member", "arrayMap"},
		{"arrayMap", "tag", ""},
		{"arrayMap", "member", ""},
	} {
		out, err := mcpLookupDocs(c.name, "", c.kind, 5)

		got := answer(t, out, err)
		if want := `"name":"` + c.want + `"`; c.want != "" && !strings.Contains(got, want) || c.want == "" && !strings.Contains(got, `"found":false`) {
			t.Errorf("%s %s: want %q, got %.120s", c.name, c.kind, c.want, got)
		}
	}

	if out, err := mcpLookupDocs("log", "", "page", 5); err == nil {
		t.Errorf("an unknown kind with a name answered %v", out)
	}

	out, err := mcpLookupDocs("", "log", "tag", 1)
	if got := answer(t, out, err); !strings.Contains(got, `"name":"cflog"`) {
		t.Errorf("searching tags for log finds cflog first: %s", got)
	}
}

// What a call returns can be a project's own setting, which each parse needs:
// the first index, the index of an edited file, and the graph of what a file
// depends on.
func TestAFileIsParsedByItsOwnProjectsResolvers(t *testing.T) {
	root := writeProject(t, map[string]string{
		".clif.json":         `{"workspaceName":"root"}`,
		"sub/.clif.json":     `{"workspaceName":"sub","mappings":{"core":"shared"},"componentResolvers":[{"match":"getSvc()","resolve":"core.Svc","prefix":"getSvc"}]}`,
		"sub/shared/Svc.cfc": `component { function greet(){} function get(){ return getSvc(); } }`,
		"sub/shared/Fac.cfc": `component { function make(){ return ""; } }`,
		"sub/app/Use.cfc":    "component {\n\tfunction a(){ var f = new core.Fac(); f.make().greet(); }\n\tfunction b(){ var s = getSvc(); s.greet(); }\n}",
	})
	use, fac := under(root, "sub/app/Use.cfc"), under(root, "sub/shared/Fac.cfc")

	resolver, resolverFor := workspaceResolver([]string{root}, []string{use, fac, under(root, "sub/shared/Svc.cfc")})

	if defs := resolver.Index.Lookup("get"); len(defs) != 1 || defs[0].ReturnComponent != "core.Svc" {
		t.Errorf("get returns core.Svc, got %+v", defs)
	}

	edges := depsForFile(use, resolverFor, resolver.Index, depsReader(resolverFor))
	if got := answer(t, edges, nil); !strings.Contains(got, "Svc.cfc") {
		t.Errorf("b calls Svc: %s", got)
	}

	ws := newMCPWorkspace(root)
	if _, _, err := ws.get(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(fac, []byte(`component { function make(){ return getSvc(); } }`), 0o600); err != nil {
		t.Fatal(err)
	}

	env, _, err := ws.get()
	if err != nil {
		t.Fatal(err)
	}

	if defs := env.resolver.Index.Lookup("make"); len(defs) != 1 || defs[0].ReturnComponent != "core.Svc" {
		t.Errorf("make returns core.Svc once edited, got %+v", defs)
	}
}
