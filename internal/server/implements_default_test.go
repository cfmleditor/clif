package server

import (
	"testing"

	"go.lsp.dev/protocol"
)

// TestDefaultToTagAttribute: the quotes of an expression in hashes were doubled
// with the rest, and the <cfargument> that made did not compile.
func TestDefaultToTagAttribute(t *testing.T) {
	for expr, want := range map[string]string{
		`"a,b"`:            `a,b`,
		`"a""b"`:           `a""b`,
		`'it''s "q"'`:      `it's ""q""`,
		`1`:                `1`,
		`false`:            `false`,
		`now()`:            `#now()#`,
		`{ a : "x" }`:      `#{ a : "x" }#`,
		`"#f( "x" )#"`:     `#"#f( "x" )#"#`,
		`"#now()#"`:        `#now()#`,
		`'#f( 'x' )# "q"'`: `#'#f( 'x' )# "q"'#`,
		`"a" & "b"`:        `#"a" & "b"#`,
	} {
		if got := defaultToTagAttribute(expr); got != want {
			t.Errorf("%s: got %s, want %s", expr, got, want)
		}

		src := "<cfcomponent>\n<cffunction name=\"f\">\n<cfargument name=\"a\" default=\"" + want + "\">\n</cffunction>\n</cfcomponent>\n"

		cfg := resolvedFormatting()
		if _, err := formatDocument(src, protocol.FormattingOptions{TabSize: 4}, &cfg); err != nil {
			t.Errorf("%s: %s does not parse: %v", expr, want, err)
		}
	}
}
