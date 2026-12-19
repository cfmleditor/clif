package lint

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// TestWellFormedTagsAreReadWhole builds tags whose end and field name are
// known, from the values and attributes that have misled the readers, and
// holds ReadMarkupTag and formFields to them.
func TestWellFormedTagsAreReadWhole(t *testing.T) {
	quoted := []string{`"x"`, `""`, `"a>b"`, `"<b>"`, `"#"`, `"#x#"`, `'it'`, `"it's"`, `"#f(a,")",">")#"`, `"# of"`, `"a # b"`, `"x#y#"`, `"page.cfm#tab="`, `"a<b"`, `"#x# &amp; #y#"`, `"javascript:go('#x#')"`, `"'"`, `"<input>"`}
	bare := []string{`x`, `#x#`, `#ffffff`, `it's`, `a=b`, `#f(a,")",">")#`, `/p/q`, `#`}
	cfOnly := []string{`replace(y,")",">")`, `f("]","}",">")`, `{"a":"1","b":">"}`, `listAppend(x,"last"," ")`, `[1,2]`, `a&"<b>"`}
	other := []string{` checked`, ` <cfif on>checked</cfif>`, ` <!--- a > b " --->`, ` data-name="other"`, ` data-id=other`, ` onclick="this.form.name='s'"`, ` <cfif v GT 1>class="a"<cfelse>class='b'</cfif>`, "\n\t"}
	pick := func(r *rand.Rand, s []string) string { return s[r.IntN(len(s))] }
	r := rand.New(rand.NewPCG(11, 12))

	for range 5000 {
		var page strings.Builder

		var want []string

		for n := range 1 + r.IntN(3) {
			name := fmt.Sprintf("f%d", n)
			tag := "<input"
			attrs := []string{` name="` + name + `"`}

			for range r.IntN(4) {
				switch r.IntN(3) {
				case 0:
					attrs = append(attrs, " a"+strconv.Itoa(r.IntN(9))+"="+pick(r, quoted))
				case 1:
					attrs = append(attrs, " b="+pick(r, bare)+" ")
				default:
					attrs = append(attrs, pick(r, other))
				}
			}

			r.Shuffle(len(attrs), func(i, j int) { attrs[i], attrs[j] = attrs[j], attrs[i] })
			one := tag + strings.Join(attrs, "") + ">"

			if got := parser.ReadMarkupTag(one, len(tag), nil); got != len(one)-1 {
				t.Fatalf("tag end wrong in %q", one)
			}

			page.WriteString(one + pick(r, []string{"", " text ", " No. # of ", "\n", "<br>"}))

			want = append(want, name)
		}

		if got := formFields(page.String(), nil); !slices.Equal(got, want) {
			t.Fatalf("formFields(%q) = %q, want %q", page.String(), got, want)
		}

		set := "<cfset x=" + pick(r, cfOnly) + pick(r, []string{"", ` z="1"`, " "}) + ">"
		if got := parser.ReadMarkupTag(set, len("<cfset"), nil); got != len(set)-1 {
			t.Fatalf("tag end wrong in %q", set)
		}
	}
}
