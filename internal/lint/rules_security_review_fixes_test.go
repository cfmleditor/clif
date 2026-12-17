package lint

import "testing"

func TestReviewFix_ScopedSafeWrapperStaysSafe(t *testing.T) {
	src := `<cfoutput>#application.encoder.encodeForHTML(url.a)# #util.val(url.b)#</cfoutput>
`
	if got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "wrap.cfm", src); len(got) != 0 {
		t.Fatalf("expected 0 findings for wrapper calls through an object, got %d: %v", len(got), got)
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
