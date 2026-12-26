package parser

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A method called on a value in parentheses was recorded as a call of a
// function of the page's own, and reported as not declared.
func TestAMethodOnAGroupIsNotABareCall(t *testing.T) {
	for src, want := range map[string]string{
		"( new A() ).save();":                    "A.save",
		"( new a.b.C( x( 1 ), \")\" ) ).save();": "?",
		"var x = ( new a.B( y ) ).save();":       "a.B.save",
		"return ( new A ).save().other();":       "A.other/1 A.save",
		"if ( ( new A() ).save() ) {}":           "A.save",
		"( new A() )?.save();":                   "A.save",
		"( a ).save();":                          "$any.save",
		"( a ?: new A() ).save().other();":       "$any.other $any.save",
		"( new A().get() ).save();":              "$any.save",
		"a[ 1 ]( 2 ).save();":                    "$any.save",
		"// it is done.\nsave();":                ".save",
		"var x = [ ...save() ];":                 ".save",
		"save();":                                ".save",
	} {
		pr := ParseWithOptions(testURI, "component {\nfunction run() {\n"+src+"\n}\n}", &ParseOptions{ExtractCalls: true, ScanAllScopes: true})

		var got []string

		for _, c := range pr.AllCalls() {
			if name := strings.ToLower(c.FuncName); name == "save" || name == "other" {
				s := c.Component + "." + c.FuncName
				if len(c.Chain) > 0 {
					s += fmt.Sprint("/", len(c.Chain))
				}

				got = append(got, s)
			}
		}

		if want == "?" {
			if slices.Contains(got, ".save") {
				t.Errorf("%s: recorded as a bare call", src)
			}

			continue
		}

		if strings.Join(got, " ") != want {
			t.Errorf("%s: got %v, want %s", src, got, want)
		}
	}
}
