package lint

import (
	"reflect"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// The shared list is what each rule read for itself, and is read once.
func TestTokenCache(t *testing.T) {
	plain := strings.Repeat("x = a.b(1); // c\n", 10)
	hashed := strings.Repeat("x = \"a#b(\"c\")#\"; /* d */ y = 1;\n", 10)

	for _, text := range []string{"", "x = 1;", plain, hashed} {
		var (
			c    tokenCache
			none *tokenCache
			want []parser.Token
		)

		sc := parser.NewSourceScanner(text)
		for tok := sc.NextSkipComments(); tok.Kind != parser.TokEOF; tok = sc.NextSkipComments() {
			want = append(want, tok)
		}

		for range 2 {
			for name, got := range map[string][]parser.Token{"cached": c.of(text), "uncached": none.of(text)} {
				if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
					t.Errorf("%s tokens of %q = %v, want %v", name, text, got, want)
				}
			}

			if got, want := c.hashed(text), scanCFMLScriptTokens(text); len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
				t.Errorf("hashed tokens of %q = %v, want %v", text, got, want)
			}
		}
	}

	var c tokenCache
	if a, b := c.of(plain), c.of(strings.Clone(plain)); &a[0] != &b[0] {
		t.Error("the same text was read twice")
	}

	if a, b := c.hashed(hashed), c.hashed(hashed); &a[0] != &b[0] {
		t.Error("the same text with #...# was read twice")
	}
}
