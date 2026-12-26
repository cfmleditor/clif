package parser

import (
	"strings"
	"testing"
)

func TestOpenHashExpr(t *testing.T) {
	// "|" marks the offset asked about.
	for src, want := range map[string]string{
		"a #f(\n| x )# b":                       "#f(\n x )#",
		"#f()|\n.g()#":                          "#f()\n.g()#",
		`<a href="#">` + "#f(\n|x)#":            "#f(\nx)#",
		"##fff #f(\n|x)#":                       "#f(\nx)#",
		"<!--- #1 ---> #f(\n|x)#":               "#f(\nx)#",
		"#a# |b #c#":                            "",
		"a{color:#fff;\n|}\nb{color:#000;}":     "",
		"$('#a').on(\n|x);\n$('#b').on(y)":      "",
		"#1 of\n|2 (#3)":                        "",
		"#f(\n\"a\n|b\")#":                      "",
		"#f(\n|x":                               "",
		"#f(\n|" + strings.Repeat("x", 9) + ")": "",
	} {
		at := strings.IndexByte(src, '|')
		text := src[:at] + src[at+1:]

		got := ""
		if open, end, ok := OpenHashExpr(text, 0, at); ok {
			got = text[open : end+1]
		}

		if got != want {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
}

// `""` inside #...# is an empty string, not an escaped quote.
func TestTagDefaultKeepsAnExpressionsQuotes(t *testing.T) {
	for attr, want := range map[string]string{
		`"#{ a: "" }#"`:            `{ a: "" }`,
		`"say ""hi"""`:             `"say ""hi"""`,
		`"""x"" #f( "", 1 )# #"""`: `"""x"" #f( "", 1 )# #"""`,
		`"## """`:                  `"## """`,
	} {
		pr := Parse("file:///a.cfc", `<cfcomponent><cffunction name="f"><cfargument name="a" default=`+attr+`></cffunction></cfcomponent>`)
		if len(pr.Funcs) != 1 || len(pr.Funcs[0].Arguments) != 1 {
			t.Fatalf("%s: funcs = %+v", attr, pr.Funcs)
		}

		if got := pr.Funcs[0].Arguments[0].DefaultExpr(); got != want {
			t.Errorf("default=%s: got %s, want %s", attr, got, want)
		}
	}
}

// `abstract function a();` returns nothing in particular: abstract, static and
// final say what kind of function it is.
func TestModifierIsNotAReturnType(t *testing.T) {
	src := "component {\n abstract function a( required t );\n abstract string function b();\n final function c() {}\n string function d() {}\n}"

	var got []string
	for _, f := range Parse("file:///a.cfc", src).Funcs {
		got = append(got, f.Name+":"+f.ReturnType)
	}

	if s := strings.Join(got, " "); s != "a: b:string c: d:string" {
		t.Errorf("got %s", s)
	}
}
