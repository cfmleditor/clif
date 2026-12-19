package lint

import (
	"context"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// findingLines is the lines rule code reports in src.
func findingLines(t *testing.T, code, name, src string) []int {
	t.Helper()

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetConfigOverrides(ConfigOverrides{Includes: []string{code}})

	run, err := runner.LintContent(context.Background(), []report.Source{{Path: name, Content: []byte(src)}})
	if err != nil {
		t.Fatal(err)
	}

	var lines []int

	for i := range run.Issues {
		if run.Issues[i].ID == code {
			lines = append(lines, run.Issues[i].Locations[0].Line)
		}
	}

	return lines
}

func TestReviewSecurityRuleGaps(t *testing.T) {
	for name, tc := range map[string]struct {
		code, file, src string
		want            []int
	}{
		"eval of a tainted local in a string": {
			"UNSAFE_DYNAMIC_EVAL", "a.cfc",
			"component { function f() {\nvar x = url.input;\nevaluate(\"#x#\");\n} }",
			[]int{3},
		},
		"eval of an interpolated name": {
			"UNSAFE_DYNAMIC_EVAL", "a.cfc",
			"component { function f(bar) {\nevaluate(\"foo.#bar#\");\n} }",
			[]int{2},
		},
		"iif of a tainted local in a string": {
			"UNSAFE_DYNAMIC_EVAL", "a.cfc",
			"component { function f() {\nvar x = url.input;\niif(c, \"#x#\", de(\"\"));\n} }",
			[]int{3},
		},
		"eval of a literal hash": {
			"UNSAFE_DYNAMIC_EVAL", "a.cfc",
			"component { function f() {\nevaluate(\"a ## b\");\n} }", nil,
		},
		"upload with allowedExtensions tag": {
			"INSECURE_FILE_UPLOAD", "a.cfm",
			"<cffile action=\"upload\" destination=\"#d#\" allowedExtensions=\".pdf,.png\">", nil,
		},
		"upload with allowedExtensions call": {
			"INSECURE_FILE_UPLOAD", "a.cfc",
			"component { function f() {\nfileUpload(destination=d, fileField=\"f\", allowedExtensions=\".pdf\");\n} }", nil,
		},
		"upload with any extension": {
			"INSECURE_FILE_UPLOAD", "a.cfm",
			"<cffile action=\"upload\" destination=\"#d#\" allowedExtensions=\"*\">",
			[]int{1},
		},
		"guard only in a comment": {
			"UNSAFE_XML_PARSE", "a.cfc",
			"component { function f() {\n// TODO: set disallow-doctype-decl\n/* 'disallow-doctype-decl' */\nvar x = createObject(\"java\", \"javax.xml.parsers.DocumentBuilderFactory\");\n} }",
			[]int{4},
		},
		"guard in code": {
			"UNSAFE_XML_PARSE", "a.cfc",
			"component { function f() {\nvar x = createObject(\"java\", \"javax.xml.parsers.DocumentBuilderFactory\");\nx.setFeature(\"http://apache.org/xml/features/disallow-doctype-decl\", true);\n} }", nil,
		},
		"guard in a tag": {
			"UNSAFE_XML_PARSE", "a.cfm",
			"<cfset x = createObject(\"java\", \"javax.xml.parsers.SAXParserFactory\")>\n<cfset x.setFeature(\"http://apache.org/xml/features/disallow-doctype-decl\", true)>", nil,
		},
		"transformer factory": {
			"UNSAFE_XML_PARSE", "a.cfc",
			"component { function f() {\nvar x = createObject(\"java\", \"javax.xml.transform.TransformerFactory\");\n} }",
			[]int{2},
		},
		"guarded transformer factory": {
			"UNSAFE_XML_PARSE", "a.cfc",
			"component { function f() {\nvar x = createObject(\"java\", \"javax.xml.transform.TransformerFactory\");\nx.setAttribute(\"http://javax.xml.XMLConstants/property/accessExternalDTD\", \"\");\n} }", nil,
		},
		"script cfhttp password": {
			"HARDCODED_SECRET", "a.cfc",
			"component { function f() {\ncfhttp(url=u, username=\"a\", password=\"s3cr3tvalue\");\n} }",
			[]int{2},
		},
		"script cfmail password from a variable": {
			"HARDCODED_SECRET", "a.cfc",
			"component { function f() {\ncfmail(to=t, password=application.mailKey);\n} }", nil,
		},
	} {
		if got := findingLines(t, tc.code, tc.file, tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%s: lines %v, want %v", name, got, tc.want)
		}
	}
}
