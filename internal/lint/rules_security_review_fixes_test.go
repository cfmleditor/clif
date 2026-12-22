package lint

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/testutil"
)

func TestReviewFix_ScopedWrapperRules(t *testing.T) {
	safe := `<cfoutput>#application.encoder.encodeForHTML(url.a)#</cfoutput>
`
	if got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "wrap.cfm", safe); len(got) != 0 {
		t.Fatalf("expected 0 findings for an encoder reached through an object, got %d: %v", len(got), got)
	}

	unsafe := `<cfoutput>#util.val(url.b)#</cfoutput>
`
	if got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "wrap2.cfm", unsafe); len(got) != 1 {
		t.Fatalf("expected 1 finding for a user method named val, got %d: %v", len(got), got)
	}
}

func TestReviewFix_WindowOpenAfterLessThanInScript(t *testing.T) {
	src := `<script>if (a<b) { window.open(u); }</script>
<script>switch (x) { case 1: window.open(u); break; default: window.open(u); }</script>
`
	if got := runSecurityRule(t, "WINDOW_OPEN_NO_NOOPENER", "lt.cfm", src); len(got) != 3 {
		t.Fatalf("expected 3 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_XSSConditionalAttributeAndScriptContext(t *testing.T) {
	cond := `<cfoutput><a <cfif active>class="on"</cfif> onclick="go('#encodeForHTML(id)#')">x</a></cfoutput>
`
	if got := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "cond.cfm", cond); len(got) != 1 {
		t.Fatalf("expected 1 finding after a conditional attribute, got %d: %v", len(got), got)
	}

	tmpl := `<cfoutput><script type="text/template"><p>#encodeForHTML(a)#</p></script>
<script><cfif x eq "#encodeForHTML(a)#">var y = 1;</cfif></script></cfoutput>
`
	if got := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "tmpl.cfm", tmpl); len(got) != 0 {
		t.Fatalf("expected 0 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_SSRFScriptInterpolationAndReassignment(t *testing.T) {
	src := `component {
	remote function f(string u) { cfhttp(url="#u#"); }
	remote function g(string u) { var u2 = u; u2 = "https://api.example.com/x"; cfhttp(url=u2); }
	remote function h(string u) { var u = "https://api.example.com/x"; cfhttp(url=u); }
}
`
	got := runSecurityRule(t, "SSRF_CFHTTP", "S.cfc", src)

	if len(got) != 1 {
		t.Fatalf("expected only f flagged, got %d: %v", len(got), got)
	}
}

func TestReviewFix_ArgumentTaintControlFlow(t *testing.T) {
	src := `component {
	remote function cond(string u) { if (isNull(u)) { u = "https://default.example/x"; } cfhttp(url=u); }
	remote function tagCond(string u) {
		if (len(u) EQ 0) {
			var u2 = "https://ok.example/x";
		}
		cfhttp(url=u);
	}
	remote function cleared(string u) { var u2 = u; u2 = "https://ok.example/x"; cfhttp(url=u2); }
	remote function localScope(string u) { local.u = "https://ok.example/x"; cfhttp(url=local.u); }
	remote function argsCleared(string u) { arguments.u = "https://ok.example/x"; cfhttp(url=arguments.u); }
	remote function wrapped(string n, string u) { u = val(n) & u; cfhttp(url=u); }
}
`
	got := runSecurityRule(t, "SSRF_CFHTTP", "Flow.cfc", src)

	// cond, tagCond and wrapped remain tainted; the rest are cleared.
	if len(got) != 3 {
		t.Fatalf("expected 3 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_WindowOpenSlashPrefixAndSwitchLabel(t *testing.T) {
	src := `<script>
window.open('/' + next, '_blank');
window.open('/reports/print.cfm?id=' + id, '_blank');
var h = { default: window.open(u) };
</script>
`
	got := runSecurityRule(t, "WINDOW_OPEN_NO_NOOPENER", "slash.cfm", src)

	if len(got) != 1 {
		t.Fatalf("expected only the bare '/' prefix flagged, got %d: %v", len(got), got)
	}
}

func TestReviewFix_MarkupInTemplateScript(t *testing.T) {
	src := `<cfoutput>
<script type="text/x-template"><input type="password" name="p" value="#user.password#"></script>
<script src="a.js">
<input type="password" name="q" value="#user.password#">
</cfoutput>
`
	if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "tmpl.cfm", src); len(got) != 2 {
		t.Fatalf("expected 2 findings (template script and after an unclosed script), got %d: %v", len(got), got)
	}
}

func TestReviewFix_ArgumentTaintClearsOnlyWhenPlain(t *testing.T) {
	src := `component {
	remote function method(string u) { u = u.trim(); cfhttp(url=u); }
	remote function interpolated(string u) { u = "http://#u#"; cfhttp(url=u); }
	remote function braceless(string u) { if (!len(u)) u = "https://default.example/x"; cfhttp(url=u); }
	remote function elseBranch(string u) { if (len(u)) { } else u = "https://default.example/x"; cfhttp(url=u); }
	remote function otherScope(string u) { variables.u = "https://api.example.com/x"; cfhttp(url=u); }
	remote function commented(string u) {
		// a fixed endpoint
		u = "https://api.example.com/x";
		cfhttp(url=u);
	}
}
`
	got := runSecurityRule(t, "SSRF_CFHTTP", "Plain.cfc", src)

	// Every function but commented stays tainted.
	if len(got) != 5 {
		t.Fatalf("expected 5 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_RequestTaintBesideSanitiser(t *testing.T) {
	src := `<cfset x = val(url.n) & url.host>
<cfhttp url="#x#">
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "beside.cfm", src); len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(got), got)
	}
}

func TestReviewFix_ScriptBodyComparisonsAndStrings(t *testing.T) {
	xss := `<cfoutput><script>for(i=0;i<cfg.length;i++){}</script><p>#encodeForHTML(a)#</p></cfoutput>
`
	if got := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "cmp.cfm", xss); len(got) != 0 {
		t.Fatalf("expected 0 findings, got %d: %v", len(got), got)
	}

	secret := `<cfoutput><script>if (a<b) {} el.innerHTML = '<input type="password" value="#user.password#">';</script></cfoutput>
`
	if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "js.cfm", secret); len(got) != 1 {
		t.Fatalf("expected 1 finding for markup in a JS string, got %d: %v", len(got), got)
	}

	open := `<script>switch (x) { case 1: w = ok ? null : window.open(u); break; }</script>
`
	if got := runSecurityRule(t, "WINDOW_OPEN_NO_NOOPENER", "tern.cfm", open); len(got) != 0 {
		t.Fatalf("expected 0 findings for a used handle, got %d: %v", len(got), got)
	}
}

func TestReviewFix_PlainOverwritesClearTaint(t *testing.T) {
	src := `component {
	remote function noSemicolons(string u) {
		var a = now()
		u = "https://api.example.com/x"
		cfhttp(url=u)
	}
	remote function multiline(string u) {
		var sql = "select 1
			from dual";
		u = "https://api.example.com/x";
		cfhttp(url=u);
	}
	remote function number(string u) { u = 8080; cfhttp(url=u); }
	remote function joined(string u) { u = "a" & "b"; cfhttp(url=u); }
	remote function cast(string u) { u = javaCast("int", u); cfhttp(url=u); }
	remote function ternary(string u) { var v = isNumeric(u) ? u : 0; cfhttp(url=v); }
}
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Clear.cfc", src); len(got) != 0 {
		t.Fatalf("expected 0 findings, got %d: %v", len(got), got)
	}

	stillTainted := `component {
	remote function braceless(string u) {
		if (len(u) EQ 0)
			u = "https://default.example/x"
		cfhttp(url=u)
	}
	remote function other(string u, string w) { var v = isNumeric(w) ? u : 0; cfhttp(url=v); }
}
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Keep.cfc", stillTainted); len(got) != 2 {
		t.Fatalf("expected 2 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_MixedSafetyAndScriptText(t *testing.T) {
	mixed := `<cfset a = encodeForHTML(url.a)>
<cfset b = url.b>
<cfset x = a & b>
<cfoutput>#x#</cfoutput>
`
	if got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "mixed.cfm", mixed); len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(got), got)
	}

	label := `<script>switch (x) { case cfg?.mode: window.open(u); break; }</script>
`
	if got := runSecurityRule(t, "WINDOW_OPEN_NO_NOOPENER", "label.cfm", label); len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(got), got)
	}

	glued := `<cfoutput><script>el.innerHTML = 'Password<input type="password" value="#user.password#">';</script></cfoutput>
`
	if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "glued.cfm", glued); len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(got), got)
	}

	cfc := `<cfoutput><script>for(i=0;i<cfc.length;i++){}</script><p>#encodeForHTML(a)#</p></cfoutput>
`
	if got := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "cfc.cfm", cfc); len(got) != 0 {
		t.Fatalf("expected 0 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_ScriptBodyLexer(t *testing.T) {
	const input = `'<input type="password" value="#user.password#">'`

	for name, body := range map[string]string{
		"less-than in a string": `var msg = 'a<b'; el.innerHTML = ` + input + `;`,
		"quote in CFML comment": "<!--- don't cache --->\nel.innerHTML = " + input + ";",
		"quote in regex":        `s = s.replace(/'/g, ''); el.innerHTML = ` + input + `;`,
		"custom-looking name":   `for(i=0;i<cf_total.length;i++){} el.innerHTML = ` + input + `;`,
		"inside a CFML branch":  `<cfif x>el.innerHTML = ` + input + `;</cfif>`,
	} {
		src := "<cfoutput><script>" + body + "</script></cfoutput>\n"
		if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "lex.cfm", src); len(got) != 1 {
			t.Errorf("%s: expected 1 finding, got %d: %v", name, len(got), got)
		}
	}

	open := `<script>case_(); switch (x) { case 1: w=ok?.5:window.open(u); }</script>
`
	if got := runSecurityRule(t, "WINDOW_OPEN_NO_NOOPENER", "half.cfm", open); len(got) != 0 {
		t.Fatalf("expected 0 findings for a used handle, got %d: %v", len(got), got)
	}
}

func TestReviewFix_ConditionalFromSyntaxTree(t *testing.T) {
	// The apostrophe in page text must not hide the branch that follows it.
	tagged := `<cfcomponent>
<cffunction name="f" access="remote">
	<cfargument name="u" type="string">
	<p>Class of: '99</p>
	<cfif len(form.x)><cfset u="https://api.example.com/x"></cfif>
	<cfhttp url="#u#">
</cffunction>
<cffunction name="g" access="remote">
	<cfargument name="u" type="string">
	<cfswitch expression="#form.x#"><cfcase value="1"><cfset u="https://api.example.com/x"></cfcase></cfswitch>
	<cfhttp url="#u#">
</cffunction>
<cffunction name="h" access="remote">
	<cfargument name="u" type="string">
	<cfset u="https://api.example.com/x">
	<cfhttp url="#u#">
</cffunction>
</cfcomponent>
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Tags.cfc", tagged); len(got) != 2 {
		t.Fatalf("expected 2 findings, got %d: %v", len(got), got)
	}

	script := `component {
	remote function loop(string u) { for (i = 1; i < 2; i++) u = "https://a.example/x"; cfhttp(url=u); }
	remote function shortCircuit(string u) { x && (u = "https://a.example/x"); cfhttp(url=u); }
	remote function caught(string u) { try { } catch (any e) { u = "https://a.example/x"; } cfhttp(url=u); }
	remote function finished(string u) { try { } finally { u = "https://a.example/x"; } cfhttp(url=u); }
	remote function locked(string u) { lock name="a" { u = "https://a.example/x"; } cfhttp(url=u); }
}
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Script.cfc", script); len(got) != 3 {
		t.Fatalf("expected 3 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_ComputedScriptTypeIsJavaScript(t *testing.T) {
	src := `<cfoutput><script type="<cfoutput>#scriptType#</cfoutput>">var e = '#encodeForJavaScript(url.email)#';</script></cfoutput>
`
	if got := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "dyn.cfm", src); len(got) != 0 {
		t.Fatalf("expected 0 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_ScriptStringsAsCFMLWritesThem(t *testing.T) {
	const input = `'<input type="password" value="#u.password#">'`

	for name, body := range map[string]string{
		"joined literals":    `e.innerHTML = '<input type="password" value="' + '#u.password#' + '">';`,
		"split attributes":   `e.innerHTML = '<input type="password" ' + 'value="#u.password#">';`,
		"variable between":   `e.innerHTML = '<input type="password" id="' + row.id + '" value="#u.password#">';`,
		"quote in hash":      `e.innerHTML = '<input type="password" value="#encodeForHTMLAttribute(u['password'])#">';`,
		"divide after hash":  `x = #w# / 2; e.innerHTML = '</b>' + ` + input + `;`,
		"divide after ++":    `i++ / 2; e.innerHTML = '</b><input type="password" value="#u.password#">';`,
		"divide after tag":   `<cfoutput>#w#</cfoutput> / 2; e.innerHTML = '</b><input type="password" value="#u.password#">';`,
		"selectors are not":  `$('#a').html(''); $('#b').html(` + input + `);`,
		"template by engine": "",
	} {
		src := "<cfoutput><script>" + body + "</script></cfoutput>\n"
		if body == "" {
			src = `<cfoutput><script type="text/x-#engine#-template"><input type="password" value="#u.password#"></script></cfoutput>`
		}

		if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "lex2.cfm", src); len(got) != 1 {
			t.Errorf("%s: expected 1 finding, got %d: %v", name, len(got), got)
		}
	}
}

func TestReviewFix_NestedFunctionsThreadsAndUndeclaredArguments(t *testing.T) {
	src := `component {
	remote function nested(string u) {
		function g() {
			u = "https://a.example/x";
		}
		cfhttp(url=u);
	}
	remote function threaded(string u) {
		thread name="t" {
			u = "https://a.example/x";
		}
		cfhttp(url=u);
	}
	remote function undeclared() {
		arguments.u = "https://a.example/x";
		cfhttp(url=arguments.u);
	}
	remote function plain(string u) {
		u = "https://a.example/x";
		cfhttp(url=u);
	}
}
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Nest.cfc", src); len(got) != 2 {
		t.Fatalf("expected 2 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_TwoReadingsOfAScriptBody(t *testing.T) {
	const input = `<input type="hidden" name="apiToken" value="#session.apiToken#">`

	for name, body := range map[string]string{
		"nested template": "var h = `<ul>${items.map(i => `" + input + "`)}</ul>`;",
		"comment between": "var h = \"<input type='hidden' name='apiToken' \" + // the token\n\"value='#session.apiToken#'>\";",
		"parenthesised":   `var h = "<div>" + (x ? "<input type='hidden' name='apiToken' value='Bearer #session.apiToken#'>" : "") + "</div>";`,
		"crlf continued":  "var h = '<p> \\\r\n" + input + "';",
		"after bogus tag": `var m = 'a<b'; el.innerHTML = '` + input + `';`,
	} {
		src := "<cfoutput><script>" + body + "</script></cfoutput>\n"
		if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "two.cfm", src); len(got) != 1 {
			t.Errorf("%s: expected 1 finding, got %d: %v", name, len(got), got)
		}
	}

	handlebars := `<cfoutput><script type="text/x-handlebars-#engine#">` + input + `</script></cfoutput>`
	if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "hb.cfm", handlebars); len(got) != 1 {
		t.Errorf("handlebars: expected 1 finding, got %d: %v", len(got), got)
	}
}

// Unclosed `#name(` expressions once took exponential time.
func TestScriptScanScalesLinearly(t *testing.T) {
	fastest := func(n int) time.Duration {
		src := "<script>var x = \"" + strings.Repeat(`#a('#a("`, n) + ";</script>\n"
		best := time.Duration(math.MaxInt64)

		for range 3 {
			start, runs := time.Now(), 0

			// Windows' clock is too coarse to time one small run.
			for runs == 0 || time.Since(start) < 50*time.Millisecond {
				runSecurityRule(t, "SECRET_IN_FORM_VALUE", "hang.cfm", src)

				runs++
			}

			best = min(best, time.Since(start)/time.Duration(runs))
		}

		return best
	}

	const scale = 8

	testutil.AssertCostRatio(t, "8x the interpolations", scale*3, func() (small, large float64) {
		return float64(fastest(2000)), float64(fastest(2000 * scale))
	})
}

func TestReviewFix_RawBodiesRowsAndPositions(t *testing.T) {
	src := `<cfcomponent>
<cffunction name="q" access="remote">
	<cfargument name="u" type="string">
	<cfquery name="x"><cfif y><cfset u="https://a.example/x"></cfif> select 1</cfquery>
	<cfhttp url="#u#">
</cffunction>
<cffunction name="o" access="remote">
	<cfargument name="u" type="string">
	<cfoutput query="rows"><cfset u="https://a.example/x"></cfoutput>
	<cfhttp url="#u#">
</cffunction>
<cffunction name="p" access="remote">
	<cfargument name="u" type="string">
	<cfoutput><cfset u="https://a.example/x"></cfoutput>
	<cfhttp url="#u#">
</cffunction>
</cfcomponent>
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Raw.cfc", src); len(got) != 2 {
		t.Fatalf("expected 2 findings, got %d: %v", len(got), got)
	}
}

func TestReviewFix_PositionsAfterAComment(t *testing.T) {
	// The region after a comment starts mid-line; offsets must follow it.
	src := `<!--- a header
comment ---><script type="text/javascript">window.open(url, '_blank');</script>
`
	if got := runSecurityRule(t, "WINDOW_OPEN_NO_NOOPENER", "after.cfm", src); len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(got), got)
	}
}

func TestReviewFix_ScriptPrefixRowsWhileAndPositions(t *testing.T) {
	annotated := `@Foo
component {
	remote function f(string u) {
		if (a) { u = 'https://ok.example/x'; }
		cfhttp(url=u);
	}
}
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Annotated.cfc", annotated); len(got) != 1 {
		t.Fatalf("annotated: expected 1 finding, got %d: %v", len(got), got)
	}

	rows := `component {
	remote function f(string u) {
		cfoutput(query="q") { u = 'https://ok.example/x'; }
		cfhttp(url=u);
	}
	remote function g(string u) {
		output query="q" { u = 'https://ok.example/x'; }
		cfhttp(url=u);
	}
	remote function h(string u) {
		savecontent variable="s" { u = 'https://ok.example/x'; }
		cfhttp(url=u);
	}
}
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Rows.cfc", rows); len(got) != 2 {
		t.Fatalf("rows: expected 2 findings, got %d: %v", len(got), got)
	}

	while := `<cfcomponent><cffunction name="f" access="remote"><cfargument name="u" type="string">
<cfquery name="q">select 1 <cfwhile condition="a"><cfset u="https://ok.example/x"></cfwhile></cfquery>
<cfhttp url="#u#">
</cffunction></cfcomponent>
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "While.cfc", while); len(got) != 1 {
		t.Fatalf("cfwhile: expected 1 finding, got %d: %v", len(got), got)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "at.cfm")

	if err := os.WriteFile(path, []byte("<cfset a = 1>\n<cfscript>\nwriteOutput(url.x);\n</cfscript>\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetConfigOverrides(ConfigOverrides{Includes: []string{"XSS_UNESCAPED_OUTPUT"}})

	run, err := runner.Lint(context.Background(), []string{path})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(run.Issues))
	}

	for _, issue := range run.Issues {
		if issue.ID == "XSS_UNESCAPED_OUTPUT" && issue.Locations[0].Line != 3 {
			t.Errorf("writeOutput reported on line %d, want 3", issue.Locations[0].Line)
		}
	}
}

func TestReviewFix_GluedSplitInputIslandsAndAppends(t *testing.T) {
	split := `<cfoutput><script>e.innerHTML = 'Pwd (required)<input type="password" ' + 'value="#u.password#">';</script></cfoutput>
`
	if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "split.cfm", split); len(got) != 1 {
		t.Fatalf("split: expected 1 finding, got %d: %v", len(got), got)
	}

	island := "component {\n remote function f(string u) {\n ```\n <cfif form.x><cfset u=\"https://a.example/x\"></cfif>\n ```\n cfhttp(url=u);\n }\n}\n"
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Island.cfc", island); len(got) != 1 {
		t.Fatalf("island: expected 1 finding, got %d: %v", len(got), got)
	}

	appended := `component {
	remote function host(string h) {
		var u = "https://";
		u &= arguments.h;
		cfhttp(url=u);
	}
	remote function path(string p) {
		var u = "https://api.example.com/";
		u &= arguments.p;
		cfhttp(url=u);
	}
}
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "Append.cfc", appended); len(got) != 1 {
		t.Fatalf("append: expected only the open host, got %d: %v", len(got), got)
	}

	html := `<cfset s = encodeForHTML(url.a)>
<cfset s &= url.b>
<cfoutput>#s#</cfoutput>
`
	if got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "append.cfm", html); len(got) != 1 {
		t.Fatalf("xss append: expected 1 finding, got %d: %v", len(got), got)
	}
}

func TestReviewFix_ClearingNeedsACertainAssignment(t *testing.T) {
	cases := map[string]struct {
		file, src string
		want      int
	}{
		"conditional host then append": {"A.cfc", `component {
	remote function f(string h, boolean x) {
		var u = "https://";
		if (x) u = "https://api.example.com/";
		u &= arguments.h;
		cfhttp(url=u);
	}
}
`, 1},
		"closure in cfset": {"closure.cfm", `<cffunction name="f" access="remote">
<cfargument name="u">
<cfset arrayEach(items, function(i) { u = "https://api.example.com/x"; })>
<cfhttp url="#u#">
</cffunction>
`, 1},
		"HTML comment": {"comment.cfm", `<cffunction name="f" access="remote">
<cfargument name="u">
<!-- <cfif form.x><cfset u="https://a.example/x"></cfif> -->
<cfhttp url="#u#">
</cffunction>
`, 1},
		"custom tag body": {"custom.cfm", `<cffunction name="f" access="remote">
<cfargument name="u">
<cf_maybe><cfset u="https://a.example/x"></cf_maybe>
<cfhttp url="#u#">
</cffunction>
`, 1},
		"certain blocks still clear": {"certain.cfm", `<cffunction name="f" access="remote">
<cfargument name="u">
<cflock name="a"><cfoutput><div><cfset u="https://a.example/x"></div></cfoutput></cflock>
<cfhttp url="#u#">
</cffunction>
`, 0},
		"certain script still clears": {"B.cfc", `component {
	remote function f(string u) {
		lock name="a" {
			var v = arguments.u;
			v = "https://a.example/x";
		}
		cfhttp(url=v);
	}
}
`, 0},
		"cfscript in cffunction": {"script.cfm", `<cffunction name="f" access="remote">
<cfargument name="u">
<cfscript>
u = "https://a.example/x";
</cfscript>
<cfhttp url="#u#">
</cffunction>
`, 0},
		"comment opener in a regex": {"regex.cfm", `<cfoutput><script>p.replace(/\/*$/, ''); var m = 'a<b'; el.innerHTML = '<input type="password" value="#u.password#">';</script></cfoutput>
`, 1},
	}

	for name, c := range cases {
		rule := "SSRF_CFHTTP"
		if name == "comment opener in a regex" {
			rule = "SECRET_IN_FORM_VALUE"
		}

		if got := runSecurityRule(t, rule, c.file, c.src); len(got) != c.want {
			t.Errorf("%s: expected %d findings, got %v", name, c.want, got)
		}
	}

	got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "named.cfm", `<cfset s = encodeForHTML(url.a)>
<cfset s &= url.b>
<cfoutput>#s#</cfoutput>
`)
	if len(got) != 1 || !strings.Contains(got[0], "url.b") {
		t.Errorf("append source: expected the unsafe url.b, got %v", got)
	}
}

// A stray # in markup or jQuery must not pair past the quote after it.
func TestReviewFix_HashExpressionsAroundStrings(t *testing.T) {
	for in, want := range map[string]string{
		`#f("#")#`:                         `f("#")`,
		`#r.run(a="#url.b#")# x`:           `r.run(a="#url.b#")`,
		`#f('a', "b#c#")#`:                 `f('a', "b#c#")`,
		`#feedbackLoop').html(d); $('#b')`: `feedbackLoop').html(d); $('`,
		`#a').x = '#b`:                     `a').x = '`,
		`#a (") --->\n<cfset b="#c#">`:     `a (") --->\n<cfset b="`,
	} {
		end := hashExprEnd(in, 1)
		if end < 0 || in[1:end] != want {
			t.Errorf("hashExprEnd(%q) read to %d, want %q", in, end, want)
		}
	}
}

// A name used only in an expression nested in a string is still used.
func TestReviewFix_NestedInterpolationCountsAsUse(t *testing.T) {
	var got []string

	forEachHashExpr(`#concat('?', 'Right(#arguments.col#, #lenFn('#arguments.n#')#)')#`, func(e string, _ int) {
		got = append(got, e)
	})

	for _, want := range []string{"arguments.col", "arguments.n"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s was not passed: %q", want, got)
		}
	}
}

// A `//` in an attribute value is not a comment.
func TestReviewFix_SlashesInAnAttributeAreText(t *testing.T) {
	if got := extractIdentRefs("#scheme#://#host#"); !slices.Contains(got, "host") {
		t.Errorf("refs = %q, want host among them", got)
	}
}

// A CF tag among an HTML tag's attributes does not end it, and a lone '#' in
// an href does not swallow what follows.
func TestReviewFix_MarkupTagReading(t *testing.T) {
	body := `<input <cfif a>checked</cfif> type="password" name="p">`

	end := findMarkupTagEnd(body, len("<input"))
	if end != len(body)-1 {
		t.Fatalf("tag ends at %d, want %d", end, len(body)-1)
	}

	if got, _ := markupTagAttr(body[len("<input"):end], "type"); got != "password" {
		t.Errorf("type = %q, want password", got)
	}

	if got, _ := markupTagAttr(` href="#" data-x="#y#"`, "data-x"); got != "#y#" {
		t.Errorf("data-x = %q, want #y#", got)
	}
}

// jsCode blanks what is not code and keeps every offset.
func TestReviewFix_JSCode(t *testing.T) {
	in := "a('x)') // ')\nb(/* ) */ `y\n)`, \"z\\\")\")"
	want := "a('  ')      \nb(        ` \n `, \"    \")"

	if got := jsCode(in); got != want {
		t.Errorf("jsCode(%q)\n got %q\nwant %q", in, got, want)
	}
}

// What a suppression covers is not cut short by a brace in a string or a tag
// in a nested comment.
func TestReviewFix_SuppressionSpans(t *testing.T) {
	src := "// @CFLintIgnore X\nfunction a() {\n  s = \"}\"; /* } */\n  b();\n}\nc();"

	if got := findBraceBlockEndLine(src, strings.Index(src, "function"), 1); got != 4 {
		t.Errorf("block ends on line %d, want 4", got)
	}

	tag := "<cfquery>\n<!--- <!--- n ---> </cfquery> --->\nx\n</cfquery>"

	if got := findMatchingCloseTagLine((&LineSuppressions{src: tag}).codeLines(), 0, 9, "cfquery"); got != 3 {
		t.Errorf("close tag on line %d, want 3", got)
	}
}

// A commented-out assignment does not make a variable unsafe.
func TestReviewFix_CommentedAssignmentIsNotOne(t *testing.T) {
	src := "<cffunction name=\"f\">\n<!--- <cfset var d = 111.12> --->\n<cfset var d = 69>\n" +
		"<cfquery name=\"q\">select #d#</cfquery>\n</cffunction>"

	if got := cfqueryParamExprsIn(t, "a.cfm", src); len(got) != 0 {
		t.Errorf("reported %q", got)
	}
}
