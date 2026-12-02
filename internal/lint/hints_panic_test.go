package lint

import "testing"

func TestShortCommentsBeforeDeclDoNotPanic(t *testing.T) {
	cases := []struct {
		name string
		path string
		src  string
	}{
		{"slash_star_slash_component", "A.cfc", "/*/\ncomponent {}\n"},
		{"slash_star_slash_func", "A.cfc", "component {\n/*/\nfunction f(a) {}\n}\n"},
		{"empty_html_comment_component", "A.cfc", "<!---->\n<cfcomponent></cfcomponent>\n"},
		{"short_html_comment_func", "A.cfc", "<cfcomponent>\n<!--->\n<cffunction name=\"f\"><cfargument name=\"a\"></cffunction>\n</cfcomponent>\n"},
		{"five_dash_html_comment", "A.cfc", "<cfcomponent>\n<!----->\n<cffunction name=\"f\"></cffunction>\n</cfcomponent>\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(_ *testing.T) {
			fc := &FileContext{Path: tc.path, Content: []byte(tc.src)}
			_ = checkComponentHintMissing(fc)
			_ = checkFunctionHintMissing(fc)
			_ = checkArgHintMissing(fc)
		})
	}
}
