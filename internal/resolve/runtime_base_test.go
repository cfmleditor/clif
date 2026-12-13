package resolve

import (
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/frameworkapi"
)

func TestRuntimeBaseLayouts(t *testing.T) {
	dir := t.TempDir()

	const (
		module = "cli/Module.cfc"
		plugin = "core/src/main/cfml/context/admin/plugin/demo/Action.cfc"
	)
	writeFiles(t, dir, map[string]string{
		module:              `component extends="modules.BaseModule" {function run(){out("hi"); verbose("ok"); typo();}}`,
		"cli/module.json":   `{"name":"sample","main":"Module.cfc"}`,
		"other/module.json": `{"name":"sample"}`,
		plugin:              `component extends="lucee.admin.plugin.Plugin" {function run(){load(); typo();}}`,
		"core/src/main/cfml/context/admin/plugin/Plugin.cfc": `component {function load(){}}`,
		"other/Plugin.cfc":             `component {function load(){}}`,
		"local/modules/BaseModule.cfc": `component {function custom(){}}`,
		"local/module.json":            `{"name":"sample","main":"Module.cfc"}`,
	})

	r := &Resolver{}
	for _, file := range []string{module, plugin} {
		got := reasonsWith(t, r, dir, file)
		if got["typo"] == "" {
			t.Errorf("missing typo diagnostic for %s: %v", file, got)
		}

		if file == module {
			expectReasons(t, got, map[string]string{"out": "", "verbose": ""})
		} else {
			expectReasons(t, got, map[string]string{"load": ""})
		}
	}

	if !frameworkapi.IsStub(r.ComponentPath("modules.BaseModule", filepath.Join(dir, "cli"))) {
		t.Error("missing LuCLI base")
	}

	for _, name := range []string{"modules.BaseModule", "lucee.admin.plugin.Plugin"} {
		if p := r.ComponentPath(name, filepath.Join(dir, "other")); p != "" {
			t.Errorf("unrelated layout: %s", p)
		}
	}

	if p := r.ComponentPath("modules.BaseModule", filepath.Join(dir, "local")); p != filepath.Join(dir, "local", "modules", "BaseModule.cfc") {
		t.Errorf("local override: %s", p)
	}
}

func TestOptionalRuntimeParents(t *testing.T) {
	for _, tc := range []struct{ parent, method string }{
		{"wirebox.system.ioc.Injector", "containsInstance"},
		{"cbsecurity.models.validators.AuthValidator", "ruleValidator"},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"Child.cfc": `component extends="` + tc.parent + `" {function run(){super.` + tc.method + `();super.typo();}}`})
		got := reasonsIn(t, dir, "Child.cfc")
		expectReasons(t, got, map[string]string{"super." + tc.method: ""})

		if got["super.typo"] == "" {
			t.Fatal(got)
		}
	}
}
