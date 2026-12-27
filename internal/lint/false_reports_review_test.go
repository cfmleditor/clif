package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
)

// TestCorrectCodeIsNotReported: code the rules reported although nothing was
// wrong with it, each beside code of the same shape that still is reported.
func TestCorrectCodeIsNotReported(t *testing.T) {
	fn := func(body string) string { return "component {\n\tfunction f(any arg1) {\n\t\t" + body + "\n\t}\n}\n" }

	const (
		unusedLocal = "UNUSED_LOCAL_VARIABLE"
		unusedPriv  = "UNUSED_PRIVATE_METHOD"
		implicit    = "IMPLICIT_STRUCT_CREATION"
		collision   = "FUNCTION_NAME_COLLISION"
		traversal   = "PATH_TRAVERSAL_FILE_OP"
		eval        = "UNSAFE_DYNAMIC_EVAL"
		xss         = "XSS_UNESCAPED_OUTPUT"
		cookie      = "INSECURE_COOKIE"
		secret      = "HARDCODED_SECRET"
		queryTypes  = "QUERYNEW_DATATYPE"
	)

	priv := func(use string) string {
		return "component {\n\tprivate function helper() { return 1; }\n\tfunction f() { " + use + " }\n}\n"
	}
	tagPriv := func(use string) string {
		return `<cfcomponent><cffunction name="helper" access="private"><cfreturn 1></cffunction><cffunction name="f">` + use + `</cffunction></cfcomponent>`
	}

	for _, tt := range []struct {
		name, code, file, src string
		want                  int
	}{
		// Unused variables.
		{"local returned whole", unusedLocal, "a.cfc", fn(`local.x = 1; return local;`), 0},
		{"local passed on", unusedLocal, "a.cfc", fn(`var x = 1; g(argumentCollection = local);`), 0},
		{"local read by key", unusedLocal, "a.cfc", fn(`var x = 1; return local[arg1];`), 0},
		{"local.y read, not x", unusedLocal, "a.cfc", fn(`local.x = 1; local.y = 2; return local.y;`), 1},
		{"chosen by a ternary", unusedLocal, "a.cfc", fn(`var x = 1; return arg1 ? x : 0;`), 0},
		{"a case label", unusedLocal, "a.cfc", fn(`var x = 1; switch (arg1) { case x: return 1; }`), 0},
		{"a struct key", unusedLocal, "a.cfc", fn(`var x = 1; return { x : 0 };`), 1},
		{"named in isDefined", unusedLocal, "a.cfc", fn(`var x = arg1; return isDefined("x.y");`), 0},
		{"named in evaluate", unusedLocal, "a.cfc", fn(`var x = 1; return evaluate("x");`), 0},
		{"named in other text", unusedLocal, "a.cfc", fn(`var x = 1; return trim("x");`), 1},
		{"read by a loop's condition", unusedLocal, "a.cfc", `<cfcomponent><cffunction name="f"><cfset var x = 1><cfloop condition="x gt 3"><cfbreak></cfloop></cffunction></cfcomponent>`, 0},

		// Private methods.
		{"named in a filter", unusedPriv, "a.cfc", priv(`filters(through="helper", only="index");`), 0},
		{"named in a list", unusedPriv, "a.cfc", priv(`before("other, helper");`), 0},
		{"named by invoke", unusedPriv, "a.cfc", priv(`invoke(this, "helper");`), 0},
		{"a word in a sentence", unusedPriv, "a.cfc", priv(`log("the helper ran");`), 1},
		{"called in text", unusedPriv, "a.cfc", tagPriv(`<cfoutput>#helper()#</cfoutput>`), 0},
		{"called by a loop's condition", unusedPriv, "a.cfc", tagPriv(`<cfloop condition="helper() lt 3"><cfbreak></cfloop>`), 0},
		{"an engine event", unusedPriv, "Application.cfc", "component {\n\tprivate function onServerStart() {}\n\tprivate function onAbort() {}\n}\n", 0},

		// Structs made by assigning to a member.
		{"a closure's parameter", implicit, "a.cfc", fn(`arg1.each(function(item) { item.done = true; });`), 0},
		{"an arrow's parameters", implicit, "a.cfc", fn(`arg1.each((item, i) => { item.done = true; });`), 0},
		{"an arrow's bare parameter", implicit, "a.cfc", fn(`arg1.each(item => { item.done = true; });`), 0},
		{"a caught error", implicit, "a.cfc", fn(`try { g(); } catch (any e) { e.extra = 1; }`), 0},
		{"a loop's variable", implicit, "a.cfc", fn(`for (item in arg1) { item.done = true; }`), 0},
		{"a tag's result", implicit, "a.cfc", fn(`cfhttp(url="x", result="res"); res.extra = 1;`), 0},
		{"a tag written as a statement", implicit, "a.cfc", fn(`http url="x" result="res"; res.extra = 1;`), 0},
		{"an argument", implicit, "a.cfc", fn(`arguments.opts = {}; opts.x = 1;`), 0},
		{"nothing made it", implicit, "a.cfc", fn(`cfhttp(url="x", result="res"); other.extra = 1;`), 1},

		// Function names.
		{"a lifecycle event", collision, "Application.cfc", "component {\n\tfunction onSessionStart() {}\n\tfunction onError(e) {}\n}\n", 0},
		{"a built-in function", collision, "a.cfc", "component {\n\tfunction isDate() {}\n}\n", 1},

		// queryNew.
		{"no columns", queryTypes, "a.cfc", fn(`return queryNew("");`), 0},
		{"columns from its rows", queryTypes, "a.cfc", fn(`return queryNew([{ id : 1 }]);`), 0},
		{"with types", queryTypes, "a.cfc", fn(`return queryNew("a,b", "integer,varchar");`), 0},
		{"without types", queryTypes, "a.cfc", fn(`return queryNew("a,b");`), 1},
		{"columns in a variable", queryTypes, "a.cfc", fn(`return queryNew(arg1);`), 1},

		// The names of untrusted scopes in text.
		{"a file called form", traversal, "a.cfm", `<cfinclude template="form.cfm">`, 0},
		{"a folder beside one that varies", traversal, "a.cfm", `<cfset x = "a"><cfinclude template="/report/form.#x#.cfm">`, 0},
		{"form.json", traversal, "a.cfc", fn(`return fileRead("/tmp/form.json");`), 0},
		{"a path from the form", traversal, "a.cfm", `<cfinclude template="/pages/#form.page#.cfm">`, 1},
		{"a file name from the url", traversal, "a.cfc", fn(`return fileRead("/tmp/#url.name#");`), 1},
		{"including form.cfm", eval, "a.cfm", `<cfinclude template="form.cfm">`, 0},
		{"including what the url names", eval, "a.cfm", `<cfinclude template="#url.page#">`, 1},
		{"evaluating the form", eval, "a.cfm", `<cfset x = evaluate("form.total")>`, 1},
		{"a text key", xss, "a.cfm", `<cfoutput>#rb.key('form.required')#</cfoutput>`, 0},
		{"a form field", xss, "a.cfm", `<cfoutput>#form.required#</cfoutput>`, 1},
		{"a form field inside a string", xss, "a.cfm", `<cfoutput>#trim("a #form.required#")#</cfoutput>`, 1},
		{"encoded inside a string", xss, "a.cfm", `<cfset x = "#encodeForHTML(form.a)#"><cfoutput>#x#</cfoutput>`, 0},
		{"encoded inside a string in place", xss, "a.cfm", `<cfoutput>#trim("a #encodeForHTML(form.a)#")#</cfoutput>`, 0},
		{"carried by a variable", xss, "a.cfm", `<cfset x = "a #form.a#"><cfoutput>#x#</cfoutput>`, 1},
		{"redirecting to form.cfm", "OPEN_REDIRECT_CFLOCATION", "a.cfm", `<cflocation url="form.cfm">`, 0},
		{"redirecting where the url says", "OPEN_REDIRECT_CFLOCATION", "a.cfm", `<cflocation url="#url.next#">`, 1},
		{"parsing form.xml", "UNSAFE_XML_PARSE", "a.cfm", `<cfset x = xmlParse("form.xml")>`, 0},
		{"parsing the form's xml", "UNSAFE_XML_PARSE", "a.cfm", `<cfset x = xmlParse(form.xml)>`, 1},

		// Cookies and secrets.
		{"attributes from a collection", cookie, "a.cfm", `<cfcookie attributeCollection="#attrs#">`, 0},
		{"httpOnly off beside a collection", cookie, "a.cfm", `<cfcookie attributeCollection="#attrs#" httpOnly="false">`, 1},
		{"a password's pattern", secret, "a.cfm", `<cfset passwordRegex = "(?=^.{7,15}$)(?=.*\d).*$">`, 0},
		{"a form's class", secret, "a.cfm", `<cfset this.forgotPasswordFormClass = "form-horizontal">`, 0},
		{"a flag", secret, "a.cfm", `<cfset framework.password = "true">`, 0},
		{"a password", secret, "a.cfm", `<cfset dbPassword = "s3cr3tValue9">`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := runNativeRuleIssues(t, tt.file, tt.code, tt.src)
			if len(got) != tt.want {
				t.Errorf("%s: got %d findings, want %d\n%s\n%+v", tt.code, len(got), tt.want, tt.src, got)
			}
		})
	}
}

// TestACatchTypeIsNotAVariable: `catch (NotFound e)` names an error type.
func TestACatchTypeIsNotAVariable(t *testing.T) {
	src := "component {\n\tfunction f() {\n\t\ttry { g(); } catch (NotFound e) { return other; }\n\t}\n}\n"

	got := runNativeRuleIssues(t, "a.cfc", "IMPLICIT_SCOPE", src)
	if len(got) != 1 || !strings.Contains(got[0].Locations[0].Message, "other") {
		t.Errorf("got %+v, want only `other`", got)
	}
}

// TestAnUnresolvedBaseIsReportedWhereItIsWritten: the word `extends` in a
// comment above the component is not its declaration.
func TestAnUnresolvedBaseIsReportedWhereItIsWritten(t *testing.T) {
	src := "/**\n * This component extends a thing.\n */\ncomponent extends=\"Nope\" {}\n"

	dir := t.TempDir()
	path := filepath.Join(dir, "A.cfc")
	writeFile(t, path, src)
	writeFile(t, filepath.Join(dir, ".cflintrc"), `{"inheritParent":false,"includes":[{"code":"INVALID_EXTENDS_TARGET"}]}`)

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}, []string{dir}))

	run, err := runner.Lint(context.Background(), []string{path})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 1 || run.Issues[0].Locations[0].Line != 4 {
		t.Errorf("got %+v, want one finding on line 4", run.Issues)
	}
}

// TestAPrivateMethodASubclassUsesIsUsed: CFML's private methods are open to
// subclasses, however far below and however they spell their base.
func TestAPrivateMethodASubclassUsesIsUsed(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		".cflintrc":        `{"inheritParent":false,"includes":[{"code":"UNUSED_PRIVATE_METHOD"}]}`,
		"models/Base.cfc":  "component {\n private function one() {}\n private function two() {}\n private function three() {}\n private function four() {}\n private function dead() {}\n private function elsewhere() {}\n}\n",
		"models/Child.cfc": "component extends=\"models.Base\" {\n function f() { one(); }\n}\n",
		"models/Grand.cfc": "<!--- extends nothing --->\n<cfcomponent extends=\"Child\">\n<cffunction name=\"g\"><cfset two()><cfinclude template=\"extra.cfm\"></cffunction>\n</cfcomponent>\n",
		"models/extra.cfm": "<cfset four()>",
		"cmds/Run.cfc":     "component extends=\"../models/Base\" {\n function h() { three(); }\n}\n",
		"other/Base.cfc":   "component {}\n",
		"other/Child.cfc":  "component extends=\"other.Base\" {\n function f() { elsewhere(); }\n}\n",
	}

	for name, src := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		writeFile(t, path, src)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	res := WorkspaceResolver(nil, []string{dir}, []string{dir})
	IndexIncludesFiles(res, cfpath.CollectCFML(res.FS, []string{dir})) // read again, as an editor does
	runner.SetResolver(res)

	run, err := runner.Lint(context.Background(), []string{filepath.Join(dir, "models", "Base.cfc")})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for _, i := range run.Issues {
		for _, l := range i.Locations {
			got = append(got, l.Variable)
		}
	}

	slices.Sort(got)

	if want := []string{"dead", "elsewhere"}; !slices.Equal(got, want) {
		t.Errorf("reported %v, want %v", got, want)
	}

	if files := extendersOf(res).named("base"); len(files) != 3 {
		t.Errorf("a file read twice is noted twice: %v", files)
	}
}
