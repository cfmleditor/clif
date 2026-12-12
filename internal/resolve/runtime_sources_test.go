package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestTaskFromScript(t *testing.T) {
	dir := t.TempDir()

	const page = "tests/tools/Runner.cfc"
	writeFiles(t, dir, map[string]string{
		"box.json": `{"scripts":{"perf":"task run tests/tools/Runner.cfc fast=true","extra":["other"]}}`,
		page:       `component {function run(){ command("server").run(); command("test").typo(); }}`,
	})

	names := []string{"commandbox"}

	r := NewResolver(vfs.OS{}, index.New(), &Settings{WorkspaceFolders: []string{dir}, Stubs: frameworkapi.For(names), ImplicitExtends: config.ImplicitExtends(names)})
	if r.extendsFor("", filepath.Join(dir, "other", "Runner.cfc")) != "" || r.extendsFor("Custom", filepath.Join(dir, page)) != "Custom" {
		t.Fatal("overrode another task")
	}

	got := reasonsWith(t, r, dir, page)
	expectReasons(t, got, map[string]string{"command.run": ""})

	if got["command.typo"] == "" {
		t.Fatal(got)
	}

	for _, bad := range []string{"task run ../Other.cfc", "task run /abs.cfc", "task run ${name}.cfc", "task run", "other run task.cfc"} {
		if taskScriptPath(bad) != "" {
			t.Fatal(bad)
		}
	}

	if taskScriptPath("TASK RUN taskFile=Job.cfc") != "Job.cfc" {
		t.Fatal("named task")
	}
}

func TestQueryCellJavaClass(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"QueryCase.cfc": `component {
 function run(){
 query name="local.qry" {echo("select 1 as number");}
 qry.number[1].getClass().getName();
 qry.number[1].getClass().typo();
 other.number[1].getClass().getName();
 qry=other;
 qry.changed[1].getClass().getName();
 }
 }`})
	got := reasonsIn(t, dir, "QueryCase.cfc")
	expectReasons(t, got, map[string]string{
		"qry.number[].getClass.getName":   "",
		"qry.number[].getClass.typo":      "method 'typo' not found on builtin native.class",
		"other.number[].getClass.getName": "variable 'other.number[]' has no component ref",
		"qry.changed[].getClass.getName":  "variable 'qry.changed[]' has no component ref",
	})
}

func TestWheelsScaffoldBase(t *testing.T) {
	dir := t.TempDir()
	source := `component extends="Controller" {function create(){ flashInsert(); typo(); }}`

	const template = "tools/vscode-ext/assets/templates/controller.cfc"
	writeFiles(t, dir, map[string]string{template: source, "other/controller.cfc": source, "wheels/Controller.cfc": "component {function flashInsert(){}}"})

	for _, path := range []string{template, "other/controller.cfc"} {
		r := &Resolver{ImplicitExtends: config.ImplicitExtends([]string{"wheels"})}

		got := reasonsWith(t, r, dir, path)
		if reason, ok := got["flashInsert"]; !ok || (reason == "") != (path == template) || got["typo"] == "" {
			t.Fatal(path, got)
		}
	}
}

func TestBootstrapKey(t *testing.T) {
	const (
		page = "coldbox/system/Bootstrap.cfc"
		src  = `component {
 function loadColdBox(){
 var appKey=locateAppKey();
 application[appKey]=new coldbox.system.web.Controller(variables.COLDBOX_APP_ROOT_PATH,appKey);
 }
 function run(){
 var appKey=locateAppKey();
 application[appKey].loadService();
 application[locateAppKey()].otherService();
 application[otherKey].wrongKey();
 }
 }`
	)

	for _, change := range []bool{false, true} {
		dir := t.TempDir()

		source := src
		if change {
			source = strings.Replace(src, "function run(){", "function run(){ var appKey=anotherKey();", 1)
		}

		writeFiles(t, dir, map[string]string{page: source, "coldbox/system/web/Controller.cfc": "component {function loadService(){} function otherService(){} function wrongKey(){}}"})
		got := reasonsIn(t, dir, page)
		unknown := "variable 'application[]' has no component ref"

		want := ""
		if change {
			want = unknown
		}

		expectReasons(t, got, map[string]string{"application[].loadService": want, "application[].otherService": "", "application[].wrongKey": unknown})
	}
}
