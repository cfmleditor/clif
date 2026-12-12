package resolve

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceLayoutPaths(t *testing.T) {
	dir := t.TempDir()

	const migration = "vendor/wheels/migrator/templates/table.cfc"
	writeFiles(t, dir, map[string]string{
		"vendor/wheels/migrator/Migration.cfc": "component { function createTable(){} }",
		migration:                              `component extends="[extends]" {function up(){createTable(); typo();}}`,
		"modules/sample/ModuleConfig.cfc":      `component {this.cfmapping="sample-cli";}`,
		"modules/sample/commands/Base.cfc":     "component {function help(){}}",
		"commands/Test.cfc":                    `component extends="commandbox.modules.sample-cli.commands.Base" {function run(){help(); absent();}}`,
		"legacy/Old.lucee":                     `class {function run(){}}`,
		"legacy/Both.cfc":                      `component {function run(){}}`,
		"legacy/Both.lucee":                    `class {function wrong(){}}`,
		"Caller.cfc":                           `component {function caller(){var obj=new legacy.Old();obj.run();obj.missing();}}`,
	})

	r := &Resolver{}
	got := reasonsWith(t, r, dir, migration)
	expectReasons(t, got, map[string]string{"createTable": ""})

	if got["typo"] == "" || r.ComponentPath("[extends]", dir) != "" {
		t.Fatal(got)
	}

	got = reasonsWith(t, r, dir, "commands/Test.cfc")
	expectReasons(t, got, map[string]string{"help": ""})

	if got["absent"] == "" || r.ComponentPath("commandbox.modules.other.commands.Base", dir) != "" {
		t.Fatal(got)
	}

	if r.ComponentPath("legacy.Old", dir) != "" {
		t.Fatal("legacy dialect enabled outside Lucee")
	}

	r = &Resolver{NativeEngine: "lucee"}
	got = reasonsWith(t, r, dir, "Caller.cfc")
	expectReasons(t, got, map[string]string{"obj.run": ""})

	if !strings.Contains(got["obj.missing"], "not found") || r.ComponentPath("legacy.Both", dir) != filepath.Join(dir, "legacy", "Both.cfc") {
		t.Fatal(got)
	}
}
