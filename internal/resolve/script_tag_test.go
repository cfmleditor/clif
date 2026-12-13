package resolve

import "testing"

func TestScriptTagLookup(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Application.cfc": `component { this.customTagPaths=expandPath("./tags"); }`,
		"page.cfm":        `<cfscript>cf_notice(text="ok"); cf_widget(); cf_typo();</cfscript>`,
		"notice.cfm":      "ok",
		"tags/Widget.cfc": "component {}",
	})
	got := reasonsIn(t, dir, "page.cfm")
	expectReasons(t, got, map[string]string{"cf_notice": "", "cf_widget": "", "cf_typo": "no qualifier, not in file"})
}
