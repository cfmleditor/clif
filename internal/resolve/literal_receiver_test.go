package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
)

func TestLiteralBeforeDot(t *testing.T) {
	for src, want := range map[string]string{
		`[ 1, [ 2 ] ].M()`:      "array",
		`return [ 1 ].M()`:      "array",
		`x = [ rows[ 1 ] ].M()`: "array",
		`"abc".M()`:             "string",
		`f( 'abc'.M() )`:        "string",
		`rows[ 1 ].M()`:         "",
		`rows[ 1 ][ 2 ].M()`:    "",
		`getRows()[ 1 ].M()`:    "",
		`rows[ "a" ].M()`:       "",
		`rows.M()`:              "",
		`getRows( [ 1 ] ).M()`:  "",
		`M()`:                   "",
	} {
		var tokens []parser.Token

		scanner := parser.NewScanner(src)
		for tok := scanner.NextSkipComments(); tok.Kind != parser.TokEOF; tok = scanner.NextSkipComments() {
			tokens = append(tokens, tok)
		}

		if want != "" {
			want = nativetype.Type(want)
		}

		if got := literalBeforeDot(tokens, strings.Index(src, "M(")); got != want {
			t.Errorf("literalBeforeDot(%s) = %q, want %q", src, got, want)
		}
	}
}
