package lint

import "testing"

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
