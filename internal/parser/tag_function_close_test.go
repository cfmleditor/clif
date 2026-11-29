package parser

import (
	"strings"
	"testing"
)

// TestAQuotedCloseTagDoesNotEndTheFunction: a </cffunction> written inside a
// quoted string, in a tag's attributes or a <cfset>/<cfif> expression, is text.
// Taking the first one for the close ended the function on that line, so the
// locals it declared above stopped typing the calls below it, and those calls
// were attributed to code outside any function.
func TestAQuotedCloseTagDoesNotEndTheFunction(t *testing.T) {
	cases := map[string]string{
		"cfif double quotes": `<cfif line CONTAINS "</cffunction>">
		<cfset done = true>
	</cfif>`,
		"cfif single quotes": `<cfif line CONTAINS '</cffunction>'>
		<cfset done = true>
	</cfif>`,
		"cfset":     `<cfset marker = "<b></cffunction>" />`,
		"cfscript":  "<cfscript>\n\t\tmarker = \"</cffunction>\";\n\t</cfscript>",
		"attribute": `<cfloop condition="line NEQ '</cffunction>'"><cfset done = true></cfloop>`,
	}

	for name, middle := range cases {
		t.Run(name, func(t *testing.T) {
			content := "<cfcomponent>\n" +
				"<cffunction name=\"copyBody\">\n" +
				"\t<cfset var reader = createObject(\"component\", \"a.Reader\")>\n" +
				"\t" + middle + "\n" +
				"\t<cfset reader.readLine()>\n" +
				"</cffunction>\n" +
				"<cffunction name=\"after\">\n" +
				"\t<cfset x = 1>\n" +
				"</cffunction>\n" +
				"</cfcomponent>"

			pr := ParseWithOptions(testURI, content, &ParseOptions{ExtractCalls: true})

			checkQuotedCloseScope(t, pr, content)
			// A <cfscript> island splits the tag walk into regions, and the
			// region after it has never typed a call from a ref the region
			// before it made: the resolver reads the function's refs for
			// that. The caller is what the scope decides.
			checkQuotedCloseCall(t, pr, name != "cfscript")
			checkQuotedCloseSpans(t, content, pr.FunctionSpans())
			checkQuotedCloseSpans(t, content, FunctionSpansOf(string(testURI), content))
		})
	}
}

// checkQuotedCloseScope holds copyBody's scope to the line before its close
// tag, and its refs to the reader it declares.
func checkQuotedCloseScope(t *testing.T, pr *ParseResult, content string) {
	t.Helper()

	wantEnd := -1

	for i, l := range strings.Split(content, "\n") {
		if strings.Contains(l, "reader.readLine()") {
			wantEnd = i + 1
		}
	}

	var body *FuncScope

	for i := range pr.Scopes {
		if pr.Scopes[i].Name == "copyBody" {
			body = &pr.Scopes[i]
		}
	}

	if body == nil || body.End != wantEnd {
		t.Fatalf("copyBody scope = %+v, want it to end on line %d", body, wantEnd)
	}

	refs, _ := pr.FuncRefs(body.Start, body.End)

	for i := range refs {
		if r := &refs[i]; r.Variable == "reader" && r.Component == "a.Reader" {
			return
		}
	}

	t.Errorf("copyBody's refs %+v lack reader -> a.Reader", refs)
}

// checkQuotedCloseCall holds reader.readLine() to copyBody, and to the
// reader's component when typed says the parse types it.
func checkQuotedCloseCall(t *testing.T, pr *ParseResult, typed bool) {
	t.Helper()

	calls := pr.AllCalls()

	for i := range calls {
		c := &calls[i]
		if c.FuncName != "readLine" {
			continue
		}

		if c.Caller != "copyBody" || (typed && c.Component != "a.Reader") {
			t.Errorf("reader.readLine() = caller %q component %q, want copyBody and a.Reader", c.Caller, c.Component)
		}

		return
	}

	t.Error("reader.readLine() was not recorded")
}

// checkQuotedCloseSpans holds copyBody's span to its own close tag, and finds
// the function after it.
func checkQuotedCloseSpans(t *testing.T, content string, spans []FunctionSpan) {
	t.Helper()

	sp, ok := FunctionSpanNamed(spans, "copyBody")
	if !ok {
		t.Fatalf("no span for copyBody in %+v", spans)
	}

	if !strings.Contains(content[sp.Body:sp.BodyEnd], "reader.readLine()") || !strings.HasPrefix(content[sp.BodyEnd:], "</cffunction>\n<cffunction") {
		t.Errorf("copyBody's span body is %q, want everything up to its own close", content[sp.Body:sp.BodyEnd])
	}

	if _, ok := FunctionSpanNamed(spans, "after"); !ok {
		t.Errorf("no span for the function after it in %+v", spans)
	}
}
