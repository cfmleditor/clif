package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// cfqueryParamExprs lints src with only CFQUERYPARAM_REQ enabled and returns
// the flagged expressions, in order.
func cfqueryParamExprs(t *testing.T, src string) []string {
	t.Helper()

	dir := t.TempDir()
	rc := `{"inheritParent": false, "includes": [{"code": "CFQUERYPARAM_REQ"}]}`

	if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, "repo.cfc")
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	for i := range run.Issues {
		msg := run.Issues[i].Message
		if msg == "" && len(run.Issues[i].Locations) > 0 {
			msg = run.Issues[i].Locations[0].Message
		}

		_, after, _ := strings.Cut(msg, "variable '")
		out = append(out, strings.TrimSuffix(after, "'."))
	}

	return out
}

// A `#...#` inside a string argument of an interpolated call is part of that
// call, not the end of it. Cutting at every '#' reported each call as three
// fragments: `helper(value="`, the inner expression, and `")`.
func TestCFQueryParamNestedHashInStringArg(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfcomponent>`,
		`<cfquery name="q">`,
		`  SELECT id FROM t`,
		`  WHERE 1 = 1`,
		`  AND #sqlHelper.searchClause(fieldName="title", value="#chr(n)#")#`,
		`  AND #fmt(a='#x#', b="say ""hi"" ##1")#`,
		`  AND x = '#arguments.raw#'`,
		`  AND y = #helper(ARGUMENTS["field#n#"])#`,
		`  AND #sqlHelper.searchClause(fieldName="code",`,
		`  value="#arguments.code#")#`,
		`</cfquery>`,
		`</cfcomponent>`,
	}, "\n")

	want := []string{
		`sqlHelper.searchClause(fieldName="title", value="#chr(n)#")`,
		`fmt(a='#x#', b="say ""hi"" ##1")`,
		`arguments.raw`,
		`helper(ARGUMENTS["field#n#"])`,
		"sqlHelper.searchClause(fieldName=\"code\",\n  value=\"#arguments.code#\")",
	}

	if got := cfqueryParamExprs(t, src); !slices.Equal(got, want) {
		t.Errorf("flagged expressions:\n got %q\nwant %q", got, want)
	}
}

// An apostrophe in the SQL text right after an expression must not make the
// scanner swallow the rest of the query.
func TestCFQueryParamApostropheAfterHash(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfquery name="q">`,
		`  SELECT '#a#' AS one, '#b#' AS two`,
		`  FROM t WHERE n = 'O''Brien' AND z = #c#`,
		`</cfquery>`,
	}, "\n")

	want := []string{"a", "b", "c"}

	if got := cfqueryParamExprs(t, src); !slices.Equal(got, want) {
		t.Errorf("flagged expressions: got %q, want %q", got, want)
	}
}

// cfqueryParamExprsIn is cfqueryParamExprs for a file of the given name,
// so a test can tell a component from a template.
func cfqueryParamExprsIn(t *testing.T, filename, src string) []string {
	t.Helper()

	dir := t.TempDir()
	rc := `{"inheritParent": false, "includes": [{"code": "CFQUERYPARAM_REQ"}]}`

	if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, filename)
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	for i := range run.Issues {
		_, after, _ := strings.Cut(run.Issues[i].Message, "variable '")
		out = append(out, strings.TrimSuffix(after, "'."))
	}

	return out
}

// A variable the code only ever assigns literals, or a numeric loop counter,
// cannot carry input into the SQL, so it needs no <cfqueryparam>.
func TestCFQueryParamExemptsConstantsAndNumericLoopIndexes(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfcomponent>`,
		`<cffunction name="find">`,
		`  <cfargument name="ids" type="string">`,
		`  <cfset var delim = "">`,
		`  <cfset var sep = ", ">`,
		`  <cfset var nl = chr(13) & chr(10)>`,
		`  <cfset var joiner = " AND " & sep>`,
		`  <cfset var i = 0>`,
		`  <cfquery name="q">`,
		`    SELECT a.id FROM t a WHERE 1 = 1`,
		`    <cfloop from="1" to="#listLen(arguments.ids)#" index="i">`,
		`      #delim# a.col#i# = <cfqueryparam value="#listGetAt(arguments.ids, i)#">`,
		`      <cfset delim = delim & " OR ">`,
		`    </cfloop>`,
		`    #sep##nl##joiner#`,
		`  </cfquery>`,
		`</cffunction>`,
		`<cfscript>`,
		`  function g() {`,
		`    var parts = "";`,
		`    for (var n = 1; n <= 3; n++) {`,
		`      parts &= ",";`,
		`    }`,
		`    queryExecute("SELECT * FROM t#n# WHERE x IN (1#parts#2)");`,
		`  }`,
		`</cfscript>`,
		`</cfcomponent>`,
	}, "\n")

	if got := cfqueryParamExprsIn(t, "repo.cfc", src); len(got) != 0 {
		t.Errorf("flagged %q, want nothing", got)
	}
}

// Each of these writes can put something other than a literal or a number
// into the variable, so it stays flagged.
func TestCFQueryParamDoesNotExemptUnsafeWrites(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"assigned input":      `<cfset var v = ",">` + "\n" + `<cfset v = url.x>`,
		"concatenated input":  `<cfset var v = ",">` + "\n" + `<cfset v = v & form.y>`,
		"interpolated string": `<cfset var v = "a#url.x#">`,
		"function result":     `<cfset var v = trim(url.x)>`,
		"list loop index":     `<cfset var v = 0>` + "\n" + `<cfloop list="#url.ids#" index="v"></cfloop>`,
		"cfparam":             `<cfparam name="v" default=",">`,
		"member write":        `<cfset var v = ",">` + "\n" + `<cfset v.key = url.x>`,
		"setVariable":         `<cfset var v = ",">` + "\n" + `<cfset setVariable("v", url.x)>`,
		"for-in":              `<cfset var v = ",">` + "\n" + `<cfscript>for (v in url) {}</cfscript>`,
		"ternary":             `<cfscript>var v = 1 > 0 ? url.x : ",";</cfscript>`,
		"continued line":      "<cfscript>var v = \",\"\n  & url.x;</cfscript>",
		"never assigned":      ``,
	}

	for name, writes := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := strings.Join([]string{
				`<cfcomponent>`,
				`<cffunction name="f">`,
				writes,
				`<cfquery name="q">SELECT 1 FROM t WHERE c = #v#</cfquery>`,
				`</cffunction>`,
				`</cfcomponent>`,
			}, "\n")

			if got := cfqueryParamExprsIn(t, "repo.cfc", src); !slices.Equal(got, []string{"v"}) {
				t.Errorf("flagged %q, want [v]", got)
			}
		})
	}
}

// A parameter is the caller's value, whatever the function assigns to it.
func TestCFQueryParamDoesNotExemptParameters(t *testing.T) {
	t.Parallel()

	src := "component {\n\tfunction f(string v = \",\") {\n\t\tv = \",\";\n\t\tqueryExecute(\"SELECT 1 FROM t WHERE c = #v#\");\n\t}\n}\n"

	dir := t.TempDir()
	rc := `{"inheritParent": false, "includes": [{"code": "QUERYPARAM_REQ"}]}`

	if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, "repo.cfc")
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 1 {
		t.Errorf("got %d issues, want 1 (the parameter v)", len(run.Issues))
	}
}

// A variables-scope name is judged across the whole component, so a write
// in another function counts; and not at all in a template, or a component
// that includes one, since writes elsewhere are unseen.
func TestCFQueryParamVariablesScope(t *testing.T) {
	t.Parallel()

	component := func(other string) string {
		return strings.Join([]string{
			`<cfcomponent>`,
			`<cfset variables.prefix = "app_">`,
			`<cffunction name="f">`,
			`<cfquery name="q">SELECT 1 FROM #variables.prefix#t</cfquery>`,
			`</cffunction>`,
			`<cffunction name="g">` + other + `</cffunction>`,
			`</cfcomponent>`,
		}, "\n")
	}

	if got := cfqueryParamExprsIn(t, "repo.cfc", component(`<cfset variables.prefix = "x_">`)); len(got) != 0 {
		t.Errorf("literal writes only: flagged %q, want nothing", got)
	}

	if got := cfqueryParamExprsIn(t, "repo.cfc", component(`<cfset variables.prefix = url.p>`)); len(got) != 1 {
		t.Errorf("input written in another function: flagged %q, want [variables.prefix]", got)
	}

	if got := cfqueryParamExprsIn(t, "repo.cfc", component(`<cfinclude template="x.cfm">`)); len(got) != 1 {
		t.Errorf("component including a template: flagged %q, want [variables.prefix]", got)
	}

	tmpl := `<cfset prefix = "app_">` + "\n" + `<cfquery name="q">SELECT 1 FROM #prefix#t</cfquery>`
	if got := cfqueryParamExprsIn(t, "page.cfm", tmpl); len(got) != 1 {
		t.Errorf("template: flagged %q, want [prefix]", got)
	}
}

// QueryParamChecker.inferSafeVariables "false" restores CFLint's behaviour.
func TestCFQueryParamInferSafeVariablesOff(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rc := `{"inheritParent": false, "includes": [{"code": "CFQUERYPARAM_REQ"}],
		"parameters": {"QueryParamChecker.inferSafeVariables": "false"}}`

	if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, "repo.cfc")
	src := "<cfcomponent><cffunction name=\"f\"><cfset var d = \",\">\n<cfquery name=\"q\">SELECT 1#d#2</cfquery></cffunction></cfcomponent>"

	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 1 {
		t.Errorf("got %d issues, want 1 with inference off", len(run.Issues))
	}
}

// A counter read inside its own from/to loop is a number, even when the
// function reuses the name for a list loop elsewhere; inside the list loop,
// or after the loop, it is not judged by the counting loop.
func TestCFQueryParamLoopCounterJudgedByEnclosingLoop(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfcomponent>`,
		`<cffunction name="f">`,
		`  <cfargument name="ids">`,
		`  <cfset var i = 0>`,
		`  <cfloop list="#arguments.ids#" index="i"></cfloop>`,
		`  <cfquery name="q">`,
		`    SELECT 1 FROM t WHERE 1 = 1`,
		`    <cfloop from="1" to="3" index="i">`,
		`      OR c#i# = 1`,
		`    </cfloop>`,
		`    <cfloop list="#arguments.ids#" index="i">`,
		`      OR d = #i#`,
		`    </cfloop>`,
		`    <cfloop from="1" to="3" index="i">`,
		`      <cfset i = url.x>`,
		`      OR e = #i#`,
		`    </cfloop>`,
		`    AND f = #i#`,
		`  </cfquery>`,
		`</cffunction>`,
		`</cfcomponent>`,
	}, "\n")

	if got := cfqueryParamExprsIn(t, "repo.cfc", src); !slices.Equal(got, []string{"i", "i", "i"}) {
		t.Errorf("flagged %q, want the list loop's, the reassigned loop's and the read after the loops", got)
	}
}

// A list loop's item is safe when the list is a literal, or a variable that
// is itself safe; not when the list comes from input.
func TestCFQueryParamListLoopOverLiteral(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfcomponent>`,
		`<cffunction name="f">`,
		`  <cfargument name="cols">`,
		`  <cfset var c = "">`,
		`  <cfset var fixed = "a,b">`,
		`  <cfquery name="q">`,
		`    SELECT 1`,
		`    <cfloop list="name,code,year" index="c">, t.#c#</cfloop>`,
		`    <cfloop list="#fixed#" index="c">, u.#c#</cfloop>`,
		`    <cfloop list="#arguments.cols#" index="c">, v.#c#</cfloop>`,
		`    <cfloop array="#arguments.cols#" item="c">, w.#c#</cfloop>`,
		`    FROM t`,
		`  </cfquery>`,
		`</cffunction>`,
		`</cfcomponent>`,
	}, "\n")

	if got := cfqueryParamExprsIn(t, "repo.cfc", src); !slices.Equal(got, []string{"c", "c"}) {
		t.Errorf("flagged %q, want the two loops over the argument", got)
	}
}

// Built-ins that can only produce a number or a date are safe, as is a
// formatter with a literal mask; a mask from input is not.
func TestCFQueryParamSafeBuiltins(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfcomponent>`,
		`<cffunction name="f">`,
		`  <cfargument name="m">`,
		`  <cfset var today = now()>`,
		`  <cfset var n = val(arguments.m) + 1>`,
		`  <cfquery name="q">`,
		`    SELECT 1 FROM t WHERE d = #DateFormat(Now(),"yyyy-mm-dd")#`,
		`    AND e = #createODBCDate(arguments.m)# AND f = #today# AND g = #n#`,
		`    AND h = #len(arguments.m)# AND i = #q.recordCount# AND j = #dateFormat(now())#`,
		`    AND k = #dateFormat(now(), arguments.m)#`,
		`    AND l = #ucase(arguments.m)#`,
		`  </cfquery>`,
		`</cffunction>`,
		`</cfcomponent>`,
	}, "\n")

	want := []string{`dateFormat(now(), arguments.m)`, `ucase(arguments.m)`}
	if got := cfqueryParamExprsIn(t, "repo.cfc", src); !slices.Equal(got, want) {
		t.Errorf("flagged %q, want %q", got, want)
	}
}

// A <cfqueryparam> value whose expression holds a string in the value's own
// quote (`"'"`) is still the tag's value, not an interpolation in the SQL.
func TestCFQueryParamValueHoldingItsOwnQuote(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfquery name="q">`,
		`  SELECT a FROM t WHERE c IN (<cfqueryparam cfsqltype="cf_sql_char" value="#Trim(ListQualify(VARIABLES.codes,"'"))#" list="true">)`,
		`  AND d = #VARIABLES.unsafe#`,
		`</cfquery>`,
	}, "\n")

	if got := cfqueryParamExprsIn(t, "page.cfm", src); !slices.Equal(got, []string{"VARIABLES.unsafe"}) {
		t.Errorf("flagged %q, want only VARIABLES.unsafe", got)
	}
}

func TestCompileCachedRegexpBounded(t *testing.T) {
	for i := range maxCompiledAllowVarCache + 64 {
		pat := "^var_" + string(rune('a'+i%26)) + "_" + strings.Repeat("x", i%17+1) + "$"
		if re := compileCachedRegexp(pat); re == nil {
			t.Fatalf("compileCachedRegexp(%q) returned nil", pat)
		}
	}

	if re := compileCachedRegexp("[invalid"); re != nil {
		t.Fatalf("compileCachedRegexp(invalid) = %v, want nil", re)
	}

	compiledAllowVarCache.mu.RLock()
	size := len(compiledAllowVarCache.entries)
	compiledAllowVarCache.mu.RUnlock()

	if size > maxCompiledAllowVarCache {
		t.Fatalf("compiledAllowVarCache size = %d, exceeds bound %d", size, maxCompiledAllowVarCache)
	}
}
