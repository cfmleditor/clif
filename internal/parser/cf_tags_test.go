package parser

import (
	"slices"
	"testing"
)

// CFTags reads tags as the parse does: a commented-out tag is none, nested
// comment and all; a '>' inside a quoted value does not end the tag; names
// are matched whole and without case; attributes are read by the CF-mode
// scanner, an unquoted value and a doubled quote included.
func TestCFTagsReadTagsAsTheParseDoes(t *testing.T) {
	src := `<!--- <cfloop array="#no#" index="x"> <!--- n ---> <cfloop array="#no2#"> --->` +
		`<CFLOOP array="#items#" index="it" hint="a > b">` +
		`<cfloopx array="#nope#">` +
		`<cfloop list="a,b" item=x></cfloop>` +
		`</CFLoop>` +
		`<cfargument name="q" default="say ""hi""">`

	tags := CFTags(src, "cfloop")

	var got []string

	for i := range tags {
		if tags[i].Close {
			got = append(got, "/")

			continue
		}

		attrs := tags[i].Attrs()
		got = append(got, attrs["array"]+"|"+attrs["index"]+"|"+attrs["item"]+"|"+attrs["hint"])
	}

	if want := []string{"#items#|it||a > b", "||x|", "/", "/"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	arg := CFTags(src, "cfargument")
	if len(arg) != 1 {
		t.Fatalf("cfargument tags: %d", len(arg))
	}

	if d, _ := arg[0].Attr("default"); d != `say ""hi""` {
		t.Errorf("default = %q", d)
	}

	if body := CFTags(`<cfreturn items[1] />`, "cfreturn")[0].Body(); body != "items[1]" {
		t.Errorf("Body = %q", body)
	}

	if got := WithoutCFTags(`a<cfargument name="x">b<!--- <cfargument name="y"> --->c`, "cfargument"); got != `ab<!--- <cfargument name="y"> --->c` {
		t.Errorf("WithoutCFTags = %q", got)
	}
}

func TestCFTagsSkipsOtherCFTagsAndCFScriptBodies(t *testing.T) {
	src := `<cfcomponent>
	<cffunction name="f">
		<cfset var a = '<cfquery name="q1" datasource="x">SELECT 1</cfquery>' />
		<cfset var b = "<cfquery name='q2' datasource='x'>SELECT 1</cfquery>" />
		<cfset var c = '<cfquery name="q3">#ListQualify(codes, "'")#</cfquery>' />
		<cfset var d = '<cffunction name="x"><cfquery name="q4">SELECT 1</cfquery></cffunction>'
			& '<cffunction name="y"><cfquery name="q5">SELECT 2</cfquery></cffunction>' />
		<cfscript>
			var e = '<cfquery name="q6">SELECT 1</cfquery>';
			var f = "</cfscript><cfquery name='q7'>SELECT 1</cfquery>";
		</cfscript>
		<cfquery name="real" datasource="x">SELECT 1</cfquery>
	</cffunction>
</cfcomponent>`

	queries := CFTags(src, "cfquery")
	if len(queries) != 2 {
		t.Fatalf("cfquery tags = %d (%+v), want 2 (open + close of real query)", len(queries), queries)
	}

	if name, _ := queries[0].Attr("name"); name != "real" {
		t.Errorf("query name = %q, want real", name)
	}

	scripts := CFTags(src, "cfscript")
	if len(scripts) != 2 || scripts[0].Close || !scripts[1].Close {
		t.Errorf("cfscript tags = %+v, want open + close pair", scripts)
	}
}
