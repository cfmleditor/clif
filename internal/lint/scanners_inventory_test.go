package lint

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// These tests record what each hand-written scanner answers today for shared
// input, so that merging them (issue #635) changes an answer only on purpose.
// A recorded answer is not necessarily a correct one. The inventory is
// .ai/docs/LINT-SCANNERS.md.

// reader is one implementation of a job, its answer written as a string.
type reader struct {
	name string
	read func(string) string
}

// unclosed is the answer of a reader that reports it found no end.
const unclosed = "-"

// upTo is the text a reader consumed, given the offset past it.
func upTo(s string, end int) string {
	if end < 0 || end > len(s) {
		return unclosed
	}

	return s[:end]
}

var stringReaders = []reader{
	{"skipQuoted", func(s string) string { return upTo(s, skipQuoted(s, 0)) }},
	{"readCFMLStringEnd", func(s string) string { return upTo(s, readCFMLStringEnd(s, 0)) }},
	{"scanHashString", func(s string) string { return upTo(s, scanHashString(s, 1, s[0], 0)) }},
	{"jsLiteral", func(s string) string {
		_, _, next := jsLiteral(s, 0)

		return upTo(s, next)
	}},
	{"skipJSString", func(s string) string { return upTo(s, skipJSString(s, 0)) }},
	{"parser.Scanner", func(s string) string {
		t := parser.NewScriptScanner(s).Next()

		return t.Value
	}},
}

var parenReaders = []reader{
	{"findMatchingParen", func(s string) string {
		if at := findMatchingParen(s, 0); at >= 0 {
			return s[:at+1]
		}

		return unclosed
	}},
	{"readBalancedParenText", func(s string) string {
		if text, ok := readBalancedParenText(s, 0); ok {
			return "(" + text + ")"
		}

		return unclosed
	}},
	{"closesAtEnd", func(s string) string {
		for i := range len(s) {
			if closesAtEnd(s[:i+1], 0) {
				return s[:i+1]
			}
		}

		return unclosed
	}},
	{"readJSBalancedParens", func(s string) string {
		if _, at, ok := readJSBalancedParens(s, 0); ok {
			return s[:at+1]
		}

		return unclosed
	}},
}

var hashReaders = []reader{
	{"forEachHashExpression", func(s string) string {
		var out []string

		forEachHashExpression(s, func(e string, _ int) { out = append(out, e) })

		return strings.Join(out, " | ")
	}},
	{"extractHashExprs", func(s string) string { return strings.Join(extractHashExprs(s), " | ") }},
	{"forEachStringHashExpr", func(s string) string {
		var out []string

		tok := parser.Token{Kind: parser.TokString, Value: `"` + s + `"`}
		forEachStringHashExpr(tok, func(e string, _ int) { out = append(out, e) })

		return strings.Join(out, " | ")
	}},
	{"appendHashExprs", func(s string) string {
		var out []string
		for _, p := range appendHashExprs(nil, s, 0) {
			out = append(out, p.text)
		}

		return strings.Join(out, " | ")
	}},
}

var tagEndReaders = []reader{
	{"findTagClose", func(s string) string { return upTo(s, findTagClose(s, 1)) }},
	{"findTagCloseOffset", func(s string) string { return upTo(s, findTagCloseOffset(s, 1)) }},
	{"findMarkupTagEnd", func(s string) string {
		if at := findMarkupTagEnd(s, 1); at >= 0 {
			return s[:at+1]
		}

		return unclosed
	}},
	{"findTagClosePos", func(s string) string {
		line, col, _ := findTagClosePos([]string{s}, 0)
		if line == 0 && col < len(s) {
			return s[:col+1]
		}

		return unclosed
	}},
	{"parser.CFTagEnd", func(s string) string {
		if at := parser.CFTagEnd(s); at >= 0 {
			return s[:at+1]
		}

		return unclosed
	}},
}

var attrReaders = []reader{
	{"extractTagAttr", func(s string) string {
		if v, ok := extractTagAttr(s, "name"); ok {
			return v
		}

		return unclosed
	}},
	{"markupTagAttr", func(s string) string {
		if v, ok := markupTagAttr(s, "name"); ok {
			return v
		}

		return unclosed
	}},
	{"parser.TagAttribute", func(s string) string { return parser.TagAttribute("<cfx "+s+">", "name") }},
}

var commentReaders = []reader{
	{"skipCFMLComment", func(s string) string { return upTo(s, skipCFMLComment(s, 0)) }},
	{"parser.SkipCFMLComment", func(s string) string { return upTo(s, parser.SkipCFMLComment(s, 0)) }},
}

// pinned is one input and each reader's answer to it, in the readers' order.
type pinned struct {
	in   string
	want []string
}

func pin(t *testing.T, readers []reader, cases []pinned) {
	t.Helper()

	for _, c := range cases {
		if len(c.want) != len(readers) {
			t.Fatalf("%q: %d answers recorded for %d readers", c.in, len(c.want), len(readers))
		}

		for i, r := range readers {
			if got := r.read(c.in); got != c.want[i] {
				t.Errorf("%s(%q) = %q, recorded %q", r.name, c.in, got, c.want[i])
			}
		}
	}
}

func TestScannersWhereAStringEnds(t *testing.T) {
	pin(t, stringReaders, []pinned{
		{"\"a\" x", []string{"\"a\"", "\"a\"", "\"a\"", "\"a\"", "\"a\"", "\"a\""}},
		{"'a''b' x", []string{"'a''b'", "'a''b'", "'a''b'", "'a'", "'a'", "'a''b'"}},
		{"\"a##b\" x", []string{"\"a##b\"", "\"a##b\"", "\"a##b\"", "\"a##b\"", "\"a##b\"", "\"a##b\""}},
		{"\"#f(\"x\")#\" x", []string{"\"#f(\"", "\"#f(\"x\")#\"", "\"#f(\"x\")#\"", "\"#f(\"", "\"#f(\"", "\"#f(\"x\")#\""}},
		{"\"a\\\"b\" x", []string{"\"a\\\"", "\"a\\\"", "\"a\\\"", "\"a\\\"b\"", "\"a\\\"b\"", "\"a\\\""}},
		{"\"two\nlines\" x", []string{"\"two\nlines\"", "\"two\nlines\"", "-", "\"two", "\"two\nlines\"", "\"two\nlines\""}},
		{"\"a#b\" x", []string{"\"a#b\"", "\"a#b\" x", "-", "\"a#b\"", "\"a#b\"", "\"a#b\""}},
		{"\"open", []string{"-", "\"open", "-", "\"open", "\"open", "\"open"}},
	})
}

func TestScannersWhereAParenCloses(t *testing.T) {
	pin(t, parenReaders, []pinned{
		{"(a(b)) x", []string{"(a(b))", "(a(b))", "(a(b))", "(a(b))"}},
		{"(f(\")\")) x", []string{"(f(\")\"))", "(f(\")\"))", "(f(\")\"))", "(f(\")\"))"}},
		{"(\"#g(\")\")#\") x", []string{"(\"#g(\")", "(\"#g(\")", "(\"#g(\")", "(\"#g(\")"}},
		{"(a /* ) */ b) x", []string{"(a /* )", "(a /* )", "(a /* )", "(a /* )"}},
		{"(a // )\n b) x", []string{"(a // )", "(a // )", "(a // )", "(a // )"}},
		{"(a <!--- ) ---> b) x", []string{"(a <!--- )", "(a <!--- )", "(a <!--- )", "(a <!--- )"}},
		{"(`)`) x", []string{"(`)", "(`)", "(`)", "(`)`)"}},
		{"('a\\')') x", []string{"('a\\')", "('a\\')", "('a\\')", "('a\\')')"}},
	})
}

func TestScannersWhatIsInterpolated(t *testing.T) {
	pin(t, hashReaders, []pinned{
		{"#a# and #b#", []string{"a | b", "a | b", "a | b", "a | b"}},
		{"##a## #b#", []string{"b", "b", "b", "b"}},
		{"#f(\"#\")#", []string{"f(\"", "f(\"#\")", "f(\"#\")", "f(\"#\")"}},
		{"#a[\"#i#\"]#", []string{"a[\" | \"]", "a[\"#i#\"]", "a[\"#i#\"]", "a[\"#i#\"]"}},
		{"#f(x, '##')#", []string{"f(x, ' | ')", "f(x, '##')", "f(x, '##')", "f(x, '##')"}},
		{"#a# #b", []string{"a", "a", "a", "a"}},
		{"# #", []string{"", "", "", ""}},
		{"#f(\")\")# #c#", []string{"f(\")\") | c", "f(\")\") | c", "f(\")\") | c", "f(\")\") | c"}},
	})
}

func TestScannersWhereATagEnds(t *testing.T) {
	pin(t, tagEndReaders, []pinned{
		{"<a b=\">\">x", []string{"<a b=\">\">", "<a b=\">\">", "<a b=\">\">", "<a b=\">\">", "<a b=\">\">"}},
		{"<cfset k=\"#f(\"a>b\")#\">x", []string{"<cfset k=\"#f(\"a>", "<cfset k=\"#f(\"a>", "<cfset k=\"#f(\"a>", "<cfset k=\"#f(\"a>", "<cfset k=\"#f(\"a>b\")#\">"}},
		{"<cfif a GT 1>x", []string{"<cfif a GT 1>", "<cfif a GT 1>", "<cfif a GT 1>", "<cfif a GT 1>", "<cfif a GT 1>"}},
		{"<a <!--- > ---> b>x", []string{"<a <!--- >", "<a <!--- >", "<a <!--- >", "<a <!--- >", "-"}},
		{"<a b=\"open>x", []string{"<a b=\"open>x", "<a b=\"open>x", "-", "-", "-"}},
		{"<a b='it''s>'>x", []string{"<a b='it''s>'>", "<a b='it''s>'>", "<a b='it''s>'>", "<a b='it''s>'>", "<a b='it''s>'>"}},
	})
}

func TestScannersWhatAnAttributeHolds(t *testing.T) {
	pin(t, attrReaders, []pinned{
		{"name=\"v\"", []string{"v", "v", "v"}},
		{"NAME='v'", []string{"v", "v", "v"}},
		{"name=v>", []string{"v>", "v>", "v"}},
		{"data-name=\"a\" name=\"b\"", []string{"b", "b", "b"}},
		{"name=\"#f(\"x\")#\"", []string{"#f(", "#f(", "#f(\"x\")#"}},
		{"name = \"a\"\"b\"", []string{"a", "a", "a\"\"b"}},
		{"name", []string{"-", "-", ""}},
		{"other=\"name=x\" name=\"y\"", []string{"y", "y", "y"}},
		{"a.name=\"c\" name=\"d\"", []string{"c", "c", "d"}},
		{"name=v/", []string{"v/", "v/", "v"}},
	})
}

func TestScannersWhereACommentEnds(t *testing.T) {
	pin(t, commentReaders, []pinned{
		{"<!--- a ---> x", []string{"<!--- a --->", "<!--- a --->"}},
		{"<!--- <!--- b ---> ---> x", []string{"<!--- <!--- b ---> --->", "<!--- <!--- b ---> --->"}},
		{"<!----> x", []string{"<!----> x", "<!----> x"}},
		{"<!---- a ----> x", []string{"<!---- a ---->", "<!---- a ---->"}},
		{"<!--- a <!----> ---> x", []string{"<!--- a <!----> ---> x", "<!--- a <!----> ---> x"}},
		{"<!--- open", []string{"<!--- open", "<!--- open"}},
	})
}
