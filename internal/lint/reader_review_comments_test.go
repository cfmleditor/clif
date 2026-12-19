package lint

import (
	"strings"
	"testing"
)

// A "<!---" in a script string opens no comment.
func TestReviewFix_CommentOpenerInAScriptString(t *testing.T) {
	src := "component {\n function f() {\n  var d = 1;\n  var open = \"<!---\";\n  d = url.id;\n" +
		"  var shut = \"--->\";\n  queryExecute(\"select * from t where a = #d#\");\n }\n}"

	if got := runNativeRule(t, "a.cfc", "QUERYPARAM_REQ", src); len(got) != 1 {
		t.Errorf("%d findings, want 1: d is assigned from url.id", len(got))
	}
}

// No reader of comment-free text takes a "<!---" in a script string for one.
func TestReviewFix_BlankedTextReadsScriptStrings(t *testing.T) {
	src := "component {\n  a = \"<!---\";\n  keep = 1;\n  <!--- gone --->\n}"

	fc := &FileContext{Path: "a.cfc", Content: []byte(src)}
	if got := fc.BlankedText(); !strings.Contains(got, "keep = 1") || strings.Contains(got, "gone") {
		t.Errorf("BlankedText = %q", got)
	}

	s := ParseSuppressions(src)
	s.path = "a.cfc"

	if got := strings.Join(s.codeLines(), "\n"); !strings.Contains(got, "keep = 1") || strings.Contains(got, "gone") {
		t.Errorf("codeLines = %q", got)
	}
}
