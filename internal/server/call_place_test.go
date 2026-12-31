package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/path"
)

// A call in a page's JavaScript is no call of a CFML function that has its
// name, and `new models.Order()` that is not found none of a function order.
// "|" is the cursor.
func TestACallIsFollowedOnlyWhereItIsCFML(t *testing.T) {
	for _, c := range []struct {
		file, src       string
		def, hover, sig bool
	}{
		{"a.cfm", "<script>proxy.sa|ve( 1 );</script>", false, false, false},
		{"a.cfm", "<script>sa|ve( 1 );</script>", false, false, false},
		{"a.cfm", "<script>$( this ).tr|im( 1 );</script>", false, false, false},
		{"a.cfm", "<cfoutput><script>$( '##a' ).fi|nd( 'b' );</script></cfoutput>", false, false, false},
		{"a.cfm", "<a onclick=\"proxy.sa|ve( 1 )\">x</a>", false, false, false},
		{"a.cfm", "<cfoutput><script>x = '#proxy.sa|ve( 1 )#';</script></cfoutput>", true, true, true},
		{"a.cfm", "<cfoutput><a href=\"#sa|ve( 1 )#\">x</a></cfoutput>", true, true, true},
		{"a.cfm", "<cfset x = proxy.sa|ve( 1 )>", true, true, true},
		{"a.cfm", "<cfset f = () => proxy.sa|ve( 1 )>", true, true, true},
		{"a.cfm", "<!--- proxy.sa|ve( 1 ) --->", true, true, false},
		{"A.cfc", "component {\n\tfunction f() {\n\t\tproxy.sa|ve( 1 );\n\t}\n}", true, true, true},
		{"A.cfc", "component {\n\tfunction f() {\n\t\tx = new models.Sa|ve( 1 );\n\t}\n}", false, false, false},
		{"A.cfc", "component {\n\tfunction f() {\n\t\tvar contentType=proxy.sa|ve( 1 );\n\t}\n}", true, true, true},
		{"A.cfc", "component {\n\tfunction f() {\n\t\tg( type=proxy.sa|ve( 1 ) );\n\t}\n}", true, true, true},
	} {
		s := newTestServer()
		s.GlobalFunctionResolution = true

		dir := t.TempDir()
		openDoc(t, s, path.ToURI(filepath.Join(dir, "Store.cfc")), "component {\n\tfunction save( id ) {}\n}")

		docURI := path.ToURI(filepath.Join(dir, c.file))
		at := strings.IndexByte(c.src, '|')
		text := strings.Replace(c.src, "|", "", 1)
		openDoc(t, s, docURI, text)

		params := func(at int) []byte {
			start := strings.LastIndexByte(text[:at], '\n') + 1

			return mustMarshal(map[string]any{
				"textDocument": map[string]any{"uri": docURI},
				"position":     map[string]any{"line": strings.Count(text[:at], "\n"), "character": at - start},
			})
		}

		def, _ := s.handleDefinition(t.Context(), params(at))
		if got := string(mustMarshal(def)) != "null"; got != c.def {
			t.Errorf("%s: definition %s", c.src, mustMarshal(def))
		}

		hover, _ := s.handleHover(t.Context(), params(at))
		if got := string(mustMarshal(hover)) != "null"; got != c.hover {
			t.Errorf("%s: hover %s", c.src, mustMarshal(hover))
		}

		sig, _ := s.handleSignatureHelp(t.Context(), params(at+strings.IndexByte(text[at:], '(')+1))
		if got := string(mustMarshal(sig)) != "null"; got != c.sig {
			t.Errorf("%s: signature help %s", c.src, mustMarshal(sig))
		}
	}
}

// `contentType=store.save()` was read as the attribute type="…" that names a
// component, so its uses were a component's: none.
func TestReferencesOfACallAfterANameEndingInType(t *testing.T) {
	s := newTestServer()
	s.References = true

	docURI := path.ToURI(filepath.Join(t.TempDir(), "A.cfc"))
	src := "component {\n\tfunction save() {}\n\tfunction f() {\n\t\tvar contentType=variables.save();\n\t\tg( type=variables.save() );\n\t}\n}"
	openDoc(t, s, docURI, src)

	for _, line := range []int{3, 4} {
		text := strings.Split(src, "\n")[line]

		got, err := s.handleReferences(t.Context(), mustMarshal(map[string]any{
			"textDocument": map[string]any{"uri": docURI},
			"position":     map[string]any{"line": line, "character": strings.Index(text, "save") + 1},
			"context":      map[string]any{"includeDeclaration": false},
		}))
		if err != nil {
			t.Fatal(err)
		}

		if n := strings.Count(string(mustMarshal(got)), `"range"`); n != 2 {
			t.Errorf("%s: %d references, want 2: %s", text, n, mustMarshal(got))
		}
	}
}
