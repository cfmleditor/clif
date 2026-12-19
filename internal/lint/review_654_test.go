package lint

import (
	"strings"
	"testing"
)

// A "<!---" in a string opens a comment that never closes, which must not stop
// the comments after it being read.
func TestReview654SuppressionAfterAnOpenerInAString(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		line int
	}{
		"tag":                             {"<cfset var p = find(\"<!---\", arguments.s)>\n<!---\n @CFLintIgnore MISSING_VAR\n--->\n<cfset y = p>\n", 5},
		"script":                          {"component {\n\tp = find(\"<!---\", s);\n\tq = find(\"--->\", s);\n}\n<!---\n @CFLintIgnore MISSING_VAR\n--->\ny = p;\n", 8},
		"script strings around the block": {"component {\n\tp = find(\"<!---\", s);\n/*\n x\n*/\n<!---\n @CFLintIgnore MISSING_VAR\n--->\ny = p;\n\tq = find(\"--->\", s);\n}\n", 9},
	} {
		if !ParseSuppressions(tc.src).IsSuppressed(tc.line, "MISSING_VAR") {
			t.Errorf("%s: line %d not suppressed", name, tc.line)
		}
	}
}

// A "/*" in a string hides nothing of a real comment later on its line.
func TestReview654BlockCommentAfterAString(t *testing.T) {
	for name, src := range map[string]string{
		"one":   "var accept = \"image/*\"; /*\n @CFLintIgnore MISSING_VAR\n*/\ny = \"b\";",
		"two":   "a(\"x/*\", \"y/*\"); /*\n @CFLintIgnore MISSING_VAR\n*/\ny = \"b\";",
		"slash": "a = \"//\"; b = \"/*\"; /*\n @CFLintIgnore MISSING_VAR\n*/\ny = \"b\";",
	} {
		if !ParseSuppressions(src).IsSuppressed(4, "MISSING_VAR") {
			t.Errorf("%s: line 4 not suppressed", name)
		}
	}
}

// A "/*" in a template's markup is text, and hides no guard below it.
func TestReview654XMLGuardBelowMarkupSlashStar(t *testing.T) {
	src := "<p>Upload image/* files only</p>\n<cfscript>\n" +
		"f = createObject(\"java\", \"javax.xml.parsers.DocumentBuilderFactory\").newInstance();\n" +
		"f.setFeature(\"http://apache.org/xml/features/disallow-doctype-decl\", true);\n</cfscript>\n"

	for _, body := range []string{src, strings.NewReplacer("<cfscript>\n", "<cfset ", "\n</cfscript>", ">").Replace(
		"<p>Upload image/* files only</p>\n" +
			"<cfset f = createObject(\"java\", \"javax.xml.parsers.DocumentBuilderFactory\").newInstance()>\n" +
			"<cfset f.setFeature(\"http://apache.org/xml/features/disallow-doctype-decl\", true)>\n")} {
		if got := runSecurityRule(t, "UNSAFE_XML_PARSE", "page.cfm", body); len(got) != 0 {
			t.Errorf("guarded factory reported: %v\n%s", got, body)
		}
	}
}

// A guard in a script comment still guards nothing.
func TestReview654XMLGuardInAComment(t *testing.T) {
	src := "<cfscript>\n// disallow-doctype-decl\n" +
		"f = createObject(\"java\", \"javax.xml.parsers.DocumentBuilderFactory\").newInstance();\n</cfscript>\n"

	if got := runSecurityRule(t, "UNSAFE_XML_PARSE", "page.cfm", src); len(got) != 1 {
		t.Errorf("findings %v", got)
	}
}

// Inline data makes a tag long without making it any less of a tag.
func TestReview654SecretInALongTag(t *testing.T) {
	long := strings.Repeat("x", 20000)

	for name, src := range map[string]string{
		"value before": `<input type="hidden" data-state="` + long + `" name="password" value="#session.password#">`,
		"holds a >":    `<input type="hidden" data-state="<` + long + `>" name="password" value="#session.password#">`,
	} {
		if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "page.cfm", src); len(got) != 1 {
			t.Errorf("%s: findings %v", name, got)
		}
	}
}
