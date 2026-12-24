package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// One server can be asked about several projects under its root, and about one
// whose settings change while it runs.
func TestMCPToolsUseTheConfigOfThePathAsked(t *testing.T) {
	root := t.TempDir()

	write := func(name, src string) {
		t.Helper()

		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	const strict = `{"workspaceName":"one","workspacePaths":["."],"linting":{"minSeverity":"FATAL"}}`

	write("one/.clif.json", strict)
	write("two/.clif.json", `{"workspaceName":"two","workspacePaths":["."],"mappings":{"lib":"src"}}`)
	write("two/src/Thing.cfc", `component { function go() {} }`)
	write("two/Use.cfc", `component { function f() { new lib.Thing().go(); } }`)
	write("one/X.cfc", `component { function f() { writeDump( 1 ); } }`)
	write("two/X.cfc", `component { function f() { writeDump( 1 ); } }`)

	ws := newMCPWorkspace(root)
	lint := newMCPLinterWithWorkspace(ws, root)

	total := func(out any, err error) string {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		b, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}

		return string(b)
	}

	one, two := []string{filepath.Join(root, "one")}, []string{filepath.Join(root, "two")}

	if got := total(lint(one, 50)); strings.Contains(got, "WRITEDUMP") {
		t.Errorf("one allows only FATAL: %s", got)
	}

	if got := total(lint(two, 50)); !strings.Contains(got, "WRITEDUMP") {
		t.Errorf("two was linted with one's settings: %s", got)
	}

	write("one/.clif.json", strings.Replace(strict, "FATAL", "INFO", 1))

	if got := total(lint(one, 50)); !strings.Contains(got, "WRITEDUMP") {
		t.Errorf("one's edited settings are not used: %s", got)
	}

	refs := total(mcpFindRefsWithWorkspace(ws, root, "lib.Thing", two, 50))
	if !strings.Contains(refs, "Use.cfc") {
		t.Errorf("two's mapping is not used: %s", refs)
	}
}
