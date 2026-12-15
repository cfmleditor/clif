package lint

import "testing"

func TestSecurityTaint_MultiHopXSSAndSanitization(t *testing.T) {
	src := `component {
	function render() {
		var raw = url.q;
		var trimmed = trim(raw);
		writeOutput(trimmed);

		var encoded = encodeForHTML(url.safe);
		writeOutput(encoded);

		var numId = val(url.id);
		writeOutput(numId);
	}
}`

	got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "View.cfc", src)
	if len(got) != 1 {
		t.Fatalf("expected 1 multi-hop XSS finding, got %d: %v", len(got), got)
	}
}

func TestSecurityTaint_MultiHopSSRFAndPathTraversal(t *testing.T) {
	ssrfSrc := `<cfscript>
target = trim(form.webhook);
cfhttp(url = target, method = "GET");
</cfscript>
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "proxy.cfm", ssrfSrc); len(got) != 1 {
		t.Fatalf("expected 1 multi-hop SSRF finding, got %d: %v", len(got), got)
	}

	pathSrc := `<cfscript>
p = url.file;
data = fileRead("/uploads/" & p);

clean = getFileFromPath(url.safeFile);
ok = fileRead("/uploads/" & clean);
</cfscript>
`
	if got := runSecurityRule(t, "PATH_TRAVERSAL_FILE_OP", "files.cfm", pathSrc); len(got) != 1 {
		t.Fatalf("expected 1 multi-hop path traversal finding, got %d: %v", len(got), got)
	}
}
