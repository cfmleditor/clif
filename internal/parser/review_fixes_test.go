package parser

import (
	"strings"
	"testing"
)

func TestForInIncompleteAtEOFNoPanic(t *testing.T) {
	t.Parallel()

	for _, src := range []string{
		"function f() {\n\tfor (x",
		"function f() {\n\tfor (var x",
		"for (x",
		"for (var x",
	} {
		occs := FindVariableOccurrences(src, "x", ScopeLocal, nil, nil, nil, false)
		_ = occs
	}
}

func TestDotMethodCallsNotRecordedAsTagOutputs(t *testing.T) {
	t.Parallel()

	src := `component {
	function run(db, client, router) {
		db.query(name="rs");
		client.http(result="res");
		router.param(name="id");
	}
}`

	pr := Parse("test.cfc", src)
	if filled := pr.FilledVars(src); len(filled) != 0 {
		t.Fatalf("expected 0 filled vars from dot method calls, got %+v", filled)
	}
}

func TestScopedWritesAndFilledVarsNameStart(t *testing.T) {
	t.Parallel()

	src := `component {
	function run() {
		variables.a = 1;
		local.c = 2;
		this.is = 3;
		request.q = 4;
		http url="https://example.com" result="variables.a";
		cfquery(name="local.c", sql="SELECT 1");
	}
}`
	pr := Parse("test.cfc", src)

	for _, tc := range []struct {
		name   string
		needle string
	}{
		{"a", "variables.a"},
		{"c", "local.c"},
		{"is", "this.is"},
		{"q", "request.q"},
	} {
		writes := pr.Writes(tc.name)
		if len(writes) == 0 {
			t.Fatalf("expected write for %q", tc.name)
		}

		want := strings.Index(src, tc.needle) + strings.IndexByte(tc.needle, '.') + 1
		if writes[0].NameStart != want {
			t.Errorf("Writes(%q) NameStart = %d (%q), want %d (%q)",
				tc.name, writes[0].NameStart, src[writes[0].NameStart:writes[0].NameStart+len(tc.name)],
				want, src[want:want+len(tc.name)])
		}
	}

	filled := pr.FilledVars(src)
	if len(filled) != 2 {
		t.Fatalf("expected 2 filled vars, got %+v", filled)
	}

	for _, v := range filled {
		got := src[v.NameStart : v.NameStart+len(v.Name)]
		if got != v.Name {
			t.Errorf("FilledVars %q NameStart=%d points to %q", v.Name, v.NameStart, got)
		}

		if v.NameStart == 0 || src[v.NameStart-1] != '.' {
			t.Errorf("FilledVars %q NameStart=%d not immediately after scope dot (prev=%q)", v.Name, v.NameStart, src[v.NameStart-1])
		}
	}
}

func TestInScriptAndInCommentByteColumnsMultibyteUTF8(t *testing.T) {
	t.Parallel()

	// "café🎉" has multi-byte UTF-8 characters (é=2 bytes/1 UTF-16, 🎉=4 bytes/2 UTF-16).
	src := "component {\n\tvar s = \"café🎉\"; // comment\n}\n"
	pr := Parse("test.cfc", src)

	line := 1
	lineStart := strings.IndexByte(src, '\n') + 1
	lineText := src[lineStart : lineStart+strings.IndexByte(src[lineStart:], '\n')]

	insideStr := strings.Index(lineText, "é")
	codeAfterStr := strings.Index(lineText, ";")
	insideComment := strings.Index(lineText, "comment")

	if pr.InScriptCode(src, line, insideStr) {
		t.Errorf("expected InScriptCode false inside multibyte string at byte col %d", insideStr)
	}

	if !pr.InScriptCode(src, line, codeAfterStr) || pr.InComment(src, line, codeAfterStr) {
		t.Errorf("expected code (not comment) at semicolon byte col %d", codeAfterStr)
	}

	if !pr.InComment(src, line, insideComment) {
		t.Errorf("expected InComment true at comment byte col %d", insideComment)
	}
}

func TestEachNamedSkipsEqualityArrowAndStaticColon(t *testing.T) {
	t.Parallel()

	src := `save(title == 1, item => item + 1, MyClass::BAR, actual = 2, real: 3)`
	open := strings.IndexByte(src, '(')

	var names []string

	eachNamed(src[open:], func(label string, _, _ int) {
		names = append(names, label)
	})

	if len(names) != 2 || names[0] != "actual" || names[1] != "real" {
		t.Fatalf("eachNamed returned %v, want [actual real]", names)
	}
}

func TestScriptTagClosureShadowing(t *testing.T) {
	t.Parallel()

	src := `component {
	function run() {
		var rs = "";
		var fn = function(rs) {
			cfquery(name="rs", sql="SELECT 1");
			cfquery(name="local.rs", sql="SELECT 2");
		};
		return rs;
	}
}`
	pr := Parse("test.cfc", src)

	spans := pr.FunctionSpans()
	if len(spans) == 0 {
		t.Fatal("expected function span")
	}

	occs := FindVariableOccurrences(src, "rs", ScopeLocal, &spans[0], spans, nil, false)
	// Should match only `var rs = ""` and `return rs;`, NOT the shadowed `rs` or closure `local.rs`.
	if len(occs) != 2 {
		t.Fatalf("expected 2 occurrences of outer local rs, got %d: %+v", len(occs), occs)
	}
}

func TestIsLoopConditionEdgeCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		src  string
		want bool
	}{
		{`cfloop(label="loop", delimiters=";", condition="i lt 3") {}`, true},
		{`loop label="loop" delimiters=";" condition="i lt 3" {}`, true},
		{`cfloop(label=getLabel(), condition="i lt 3") {}`, true},
		{`<cfloop condition="i lt 3">`, true},
		{"// loop\nfoo(condition=\"x\")", false},
		{"loop = 1\ncondition = \"a\"", false},
		{`var x = { condition: "i lt 3" };`, false},
	}

	for _, tc := range cases {
		at := strings.LastIndex(tc.src, `"`)

		at = strings.LastIndex(tc.src[:at], `"`)
		if got := IsLoopCondition(tc.src, at); got != tc.want {
			t.Errorf("IsLoopCondition(%q) = %v, want %v", tc.src, got, tc.want)
		}
	}
}
