package resolve

import (
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

func TestLocalElsewhere(t *testing.T) {
	const run = "function run() { var details = getIt(); }\n"

	for name, c := range map[string]struct{ src, want string }{
		"another function's var":   {"component {\n" + run + "function b() { details.error(); }\n}", "run"},
		"another function's local": {"component {\nfunction run() { local.details = getIt(); }\nfunction b() { details.error(); }\n}", "run"},
		"tag syntax": {
			"<cfcomponent>\n<cffunction name=\"run\">\n<cfset var details = getIt()>\n</cffunction>\n" +
				"<cffunction name=\"b\">\n<cfset details.error()>\n</cffunction>\n</cfcomponent>", "run",
		},
		"the function's own var":  {"component {\n" + run + "function b() { var details = getIt(); details.error(); }\n}", ""},
		"the function's argument": {"component {\n" + run + "function b( details ) { details.error(); }\n}", ""},
		"a closure in the function": {
			"component {\nfunction run() {\nvar details = getIt();\neach( function() {\ndetails.error();\n} );\n}\n}", "",
		},
		"unscoped write elsewhere": {"component {\n" + run + "function c() { details = getIt(); }\nfunction b() { details.error(); }\n}", ""},
		"variables write elsewhere": {
			"component {\n" + run + "function c() { variables.details = getIt(); }\nfunction b() { details.error(); }\n}", "",
		},
		"filled by a tag": {
			"component {\n" + run + "function c() { cfhttp( url = u, result = \"details\" ); }\nfunction b() { details.error(); }\n}", "",
		},
		"a property":        {"component {\nproperty name=\"details\";\n" + run + "function b() { details.error(); }\n}", ""},
		"declared twice":    {"component {\n" + run + "function c() { var details = 1; }\nfunction b() { details.error(); }\n}", "run"},
		"declared nowhere":  {"component {\nfunction b() { details.error(); }\n}", ""},
		"a scoped receiver": {"component {\n" + run + "function b() { variables.details.error(); }\n}", ""},
	} {
		t.Run(name, func(t *testing.T) {
			pr := parser.ParseWithOptions(cfpath.ToURI(filepath.Join(t.TempDir(), "A.cfc")), c.src, &parser.ParseOptions{ExtractCalls: true})

			for _, call := range pr.AllCalls() {
				if call.FuncName != "error" {
					continue
				}

				if got := LocalElsewhere(pr, &call); got != c.want {
					t.Errorf("LocalElsewhere = %q, want %q", got, c.want)
				}

				return
			}

			t.Fatal("the call was not recorded")
		})
	}
}
