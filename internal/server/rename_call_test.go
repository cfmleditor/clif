package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// renameAtMark renames what | stands in, in the first of files, to bar, and
// answers every file's text after it.
func renameAtMark(t *testing.T, files [][2]string) (map[string]string, error) {
	t.Helper()

	dir := t.TempDir()

	var pos protocol.Position

	for i, f := range files {
		if i == 0 {
			at := strings.Index(f[1], "|")
			files[0][1] = f[1][:at] + f[1][at+1:]
			line, char := parser.PositionAt(files[0][1], at)
			pos = protocol.Position{Line: uint32(line), Character: uint32(char)}
		}

		if err := os.WriteFile(filepath.Join(dir, f[0]), []byte(files[i][1]), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := newTestServer()
	s.Features.Rename = true
	s.Features.RenameCrossFile = true
	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	first := cfpath.ToURI(filepath.Join(dir, files[0][0]))
	openDoc(t, s, first, files[0][1])

	edit, err := renameTo(t, s, first, pos.Line, pos.Character, "bar")
	if err != nil {
		return nil, err
	}

	out := map[string]string{}
	for _, f := range files {
		out[f[0]] = applyTextEdits(t, f[1], edit.Changes[cfpath.ToURI(filepath.Join(dir, f[0]))])
	}

	return out, nil
}

// A method is renamed from a call of it as from its declaration.
func TestRenameAMethodFromACall(t *testing.T) {
	const a = "component {\n\tfunction foo() { return 1; }\n\tfunction two() { return foo() + this.foo(); }\n}"

	want := strings.ReplaceAll(a, "foo", "bar")

	for name, files := range map[string][][2]string{
		"its own":       {{"A.cfc", strings.Replace(a, "return foo", "return f|oo", 1)}},
		"at the name":   {{"A.cfc", strings.Replace(a, "return foo", "return |foo", 1)}},
		"through this":  {{"A.cfc", strings.Replace(a, "this.foo", "this.foo|", 1)}},
		"on another's":  {{"B.cfc", "component {\n\tfunction go() { var a = new A(); a.f|oo(); }\n}"}, {"A.cfc", a}},
		"in a template": {{"b.cfm", "<cfset a = new A()>\n<cfoutput>é #a.fo|o()#</cfoutput>"}, {"A.cfc", a}},
		"of a base":     {{"B.cfc", "component extends=\"A\" {\n\tfunction go() { return fo|o(); }\n}"}, {"A.cfc", a}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := renameAtMark(t, files)
			if err != nil {
				t.Fatal(err)
			}

			if got["A.cfc"] != want {
				t.Errorf("A.cfc is %q", got["A.cfc"])
			}

			for file, text := range got {
				if strings.Contains(text, "foo") {
					t.Errorf("%s keeps the old name: %q", file, text)
				}
			}
		})
	}
}

func TestRenameFromACallRefusesWhatIsNotTheProjects(t *testing.T) {
	for _, call := range []string{"le|n( 1 )", "unkno|wn()", "x.fo|o()"} {
		if got, err := renameAtMark(t, [][2]string{{"A.cfc", "component {\n\tfunction go( x ) { return " + call + "; }\n}"}}); err == nil {
			t.Errorf("%s: renamed to %q", call, got)
		}
	}
}

// A scope's name passed on is the scope.
func TestRenameAFunctionNamedAsAScope(t *testing.T) {
	const src = "component {\n\tfunction sess|ion() { return structKeyExists( session, \"a\" ); }\n\tfunction b() { return session(); }\n}"

	got, err := renameAtMark(t, [][2]string{{"A.cfc", src}})
	if err != nil {
		t.Fatal(err)
	}

	want := "component {\n\tfunction bar() { return structKeyExists( session, \"a\" ); }\n\tfunction b() { return bar(); }\n}"
	if got["A.cfc"] != want {
		t.Errorf("got %q", got["A.cfc"])
	}
}

// A setter the bean factory injects through keeps its name; one of no bean is
// renamed.
func TestRenameRefusesAnInjectedSetter(t *testing.T) {
	dir := t.TempDir()
	src := "component {\n\tfunction setMailer( m ) {}\n\tfunction setTitle( t ) {}\n}"
	page, mailer := filepath.Join(dir, "Page.cfc"), filepath.Join(dir, "mailer.cfc")

	for path, text := range map[string]string{page: src, mailer: "component {}"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := newTestServer()
	s.Features.Rename = true
	s.Features.RenameCrossFile = true
	s.WorkspaceFolders = []string{dir}
	s.BeanPaths = map[string]string{"": dir}
	s.indexWorkspace()
	openDoc(t, s, cfpath.ToURI(page), src)

	if _, err := renameTo(t, s, cfpath.ToURI(page), 1, 12, "setPost"); err == nil || !strings.Contains(err.Error(), "bean factory") {
		t.Errorf("setMailer: %v, want a refusal that names the bean factory", err)
	}

	if _, err := renameTo(t, s, cfpath.ToURI(page), 2, 12, "setName"); err != nil {
		t.Errorf("setTitle: %v", err)
	}
}

// A call in a loop's condition is renamed with the others, hashes or none.
func TestRenameReachesALoopsCondition(t *testing.T) {
	got, err := renameAtMark(t, [][2]string{
		{"It.cfc", "component {\n\tfunction has|Next() {}\n}"},
		{"a.cfm", "<cfset it = new It()>\n<cfloop condition=\"it.hasNext() and #it.hasNext()#\"></cfloop>"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if want := "<cfset it = new It()>\n<cfloop condition=\"it.bar() and #it.bar()#\"></cfloop>"; got["a.cfm"] != want {
		t.Errorf("got %q", got["a.cfm"])
	}
}

func TestReferencesReachALoopsCondition(t *testing.T) {
	src := "<cfset n = 0>\n<cfloop condition=\"n lt 3 and #n# gt 0\"><cfset n = n + 1></cfloop>"

	if got := len(parser.FindVariableOccurrences(src, "n", parser.ScopeVariables, nil, nil, nil, false)); got != 5 {
		t.Errorf("%d uses of n, want 5", got)
	}
}
