package server

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// Functions that share a line each take their own text, in UTF-16 units, wide
// characters or a CRLF in the line or not.
func TestOutlineOfFunctionsOnOneLine(t *testing.T) {
	for name, src := range map[string]string{
		"one line":        "component {\n" + strings.Repeat("function f(){} ", 5) + "\n}\n",
		"wide characters": "component {\nfunction y(){} /* é日本😀 */ function z(){}\n}\n",
		"crlf":            "component {\r\nfunction a(){} function b(){}\r\n  function c(){\r\n  }\r\n}\r\n",
	} {
		syms := buildDocumentSymbols("file:///w/S.cfc", parser.Parse("file:///w/S.cfc", src))
		if len(syms) != 1 {
			t.Fatalf("%s: got %d top-level symbols, want the component", name, len(syms))
		}

		lines := strings.Split(src, "\n")

		for _, m := range syms[0].Children {
			first := utf16.Encode([]rune(lines[m.Range.Start.Line]))[m.Range.Start.Character:]
			last := utf16.Encode([]rune(lines[m.Range.End.Line]))[:m.Range.End.Character]

			if head, tail := string(utf16.Decode(first)), string(utf16.Decode(last)); !strings.HasPrefix(head, "function "+m.Name) || !strings.HasSuffix(tail, "}") {
				t.Errorf("%s: %s is from %q to %q, want its own text", name, m.Name, head, tail)
			}
		}
	}
}

// Many functions on one line cost the line once: 16,000 of them took 2.3 s when
// each measured the line again.
func TestOutlineOfManyFunctionsOnOneLineIsLinear(t *testing.T) {
	src := "component {\n" + strings.Repeat("function f(){}", 16000) + "\n}\n"
	pr := parser.Parse("file:///w/Long.cfc", src)

	start := time.Now()
	syms := buildDocumentSymbols("file:///w/Long.cfc", pr)

	if took := time.Since(start); took > time.Second {
		t.Errorf("an outline of 16,000 functions on one line took %v, want well under a second", took)
	}

	if len(syms) != 1 || len(syms[0].Children) != 16000 {
		t.Errorf("got %d symbols, want the component with 16000 methods", len(syms))
	}
}

// TestOutlineNestsWhatIsWrittenInside: a function inside another, or inside a
// describe() block, is listed under it, and no two siblings overlap.
func TestOutlineNestsWhatIsWrittenInside(t *testing.T) {
	src := `component extends="testbox.system.BaseSpec" {
	function run() {
		describe( "outer", function() {
			it( "works", function() {} );
			function helper() {
				return 1;
			}
			describe( "inner", function() {
				function closer() {
				}
			} );
		} );
		function late() {
			function deep() {
			}
		}
	}
	function other() {} function beside() {}
}`

	var got []string

	var walk func(syms []protocol.DocumentSymbol, path string)

	walk = func(syms []protocol.DocumentSymbol, path string) {
		for i := range syms {
			got = append(got, path+syms[i].Name)

			if i > 0 && posBefore(syms[i].Range.Start, syms[i-1].Range.End) {
				t.Errorf("%s overlaps the symbol before it", syms[i].Name)
			}

			walk(syms[i].Children, path+syms[i].Name+"/")
		}
	}

	walk(buildDocumentSymbolsWithFrameworks("file:///w/ASpec.cfc", parser.Parse("file:///w/ASpec.cfc", src), []string{"testbox"}), "")

	want := []string{
		"ASpec", "ASpec/run", "ASpec/run/late", "ASpec/run/late/deep", "ASpec/run/outer",
		"ASpec/run/outer/works", "ASpec/run/outer/helper", "ASpec/run/outer/inner", "ASpec/run/outer/inner/closer", "ASpec/other", "ASpec/beside",
	}

	slices.Sort(got)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("outline\n\t%v, want\n\t%v", got, want)
	}
}

// TestOutlineNamesEverySymbol: an editor refuses the whole outline over one
// with no name.
func TestOutlineNamesEverySymbol(t *testing.T) {
	for file, tc := range map[string]struct {
		src  string
		want []string
	}{
		"Router.cfc": {
			`component { function configure() { route( "" ); get( "" ); addRoute( pattern = "/old", handler = "x" ); } }`,
			[]string{"Router", "configure", "/", "GET /", "/old"},
		},
		"ColdBox.cfc": {
			`component { function configure() { settings = { "": 1 }; settings[ "bar" ] = 2; settings.db[ "host" ] = 3; } }`,
			[]string{"ColdBox", "configure", "setting", "bar", "db.host"},
		},
		"TwoSpec.cfc": {
			"component extends=\"testbox.system.BaseSpec\" { function run() { describe( \"two\n\t\tlines\", function() {} ); } }",
			[]string{"TwoSpec", "run", "two lines"},
		},
		"Tag.cfc": {`<cfcomponent><cffunction name=" "></cffunction></cfcomponent>`, []string{"Tag"}},
	} {
		var got []string

		var walk func(syms []protocol.DocumentSymbol)

		walk = func(syms []protocol.DocumentSymbol) {
			for i := range syms {
				got = append(got, syms[i].Name)
				walk(syms[i].Children)
			}
		}

		u := uri.URI("file:///w/" + file)
		walk(buildDocumentSymbolsWithFrameworks(u, parser.Parse(u, tc.src), []string{"coldbox", "testbox"}))

		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: outline %q, want %q", file, got, tc.want)
		}
	}
}

// TestAPageIsNotAComponent: a .cfm page may show a component's code.
func TestAPageIsNotAComponent(t *testing.T) {
	src := "<cfscript>\nfunction a() {\n}\n</cfscript>\n<pre>\ncomponent {\n}\n</pre>\n"

	syms := buildDocumentSymbols("file:///w/page.cfm", parser.Parse("file:///w/page.cfm", src))
	if len(syms) != 1 || syms[0].Name != "a" || syms[0].Kind != protocol.SymbolKindFunction {
		t.Errorf("outline = %+v, want the function a alone", syms)
	}
}
