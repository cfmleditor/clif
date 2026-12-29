package refs

import (
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

func TestByNameReviewFixes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "statement-form cfinvoke",
			src:  "component {\n\tfunction run() {\n\t\tcfinvoke component=\"A\" method=\"save\";\n\t}\n}",
			want: 1,
		},
		{
			name: "cfinvoke with new A()",
			src:  "component {\n\tfunction run() {\n\t\tcfinvoke component = new A() method = \"save\";\n\t}\n}",
			want: 1,
		},
		{
			name: "cfreturn function value",
			src:  "<cfcomponent>\n\t<cffunction name=\"save\"></cffunction>\n\t<cffunction name=\"get\"><cfreturn save></cffunction>\n</cfcomponent>",
			want: 1,
		},
		{
			name: "self-closing cfset function value",
			src:  "<cfcomponent>\n\t<cffunction name=\"save\"></cffunction>\n\t<cffunction name=\"get\"><cfset fn = save /></cffunction>\n</cfcomponent>",
			want: 1,
		},
		{
			name: "invoke inside cfoutput hash",
			src:  "<cfoutput>#invoke(svc, \"save\")#</cfoutput>",
			want: 1,
		},
		{
			name: "comment and HTML attribute do not suppress passed function",
			src:  "<cfcomponent>\n\t<cffunction name=\"save\"></cffunction>\n\t<cffunction name=\"run\">\n\t\t<input id=\"save\">\n\t\t<cfscript>\n\t\t\t// save = 1\n\t\t\tarrayMap(rows, save);\n\t\t</cfscript>\n\t</cffunction>\n</cfcomponent>",
			want: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pr := parser.Parse("test.cfc", tc.src)
			m := &matcher{file: "test.cfc", content: tc.src, pr: pr, names: []string{"save"}}
			m.addOtherUses()

			if len(m.calls) != tc.want {
				t.Fatalf("got %d calls (%+v), want %d", len(m.calls), m.calls, tc.want)
			}

			if tc.name == "cfinvoke with new A()" && m.calls[0].Component != "A" {
				t.Fatalf("expected Component %q, got %q", "A", m.calls[0].Component)
			}
		})
	}
}
