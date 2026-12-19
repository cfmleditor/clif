package lint

import (
	"strings"
	"testing"
)

// Each input here once cost time quadratic in its size.
func TestReviewPathologicalInputsScaleLinearly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping scaling benchmark under -short")
	}

	want := func(string) bool { return true }
	repeat := func(unit string) func(int) string {
		return func(n int) string { return strings.Repeat(unit, n) }
	}
	chunk := func(kind chunkKind) func(string) {
		return func(s string) {
			var out []markupTag

			scanMarkupTagsInChunk(s, 0, want, &out, kind)
		}
	}

	for name, tc := range map[string]struct {
		input func(int) string
		small int
		run   func(string)
	}{
		"unclosed /*":     {repeat("/* x "), 2000, func(s string) { jsStringBytes(s) }},
		"unclosed script": {repeat("<script>x "), 1000, chunk(markupChunk)},
		"unclosed server tag": {repeat("<cfset x "), 1000, func(s string) {
			var out []markupTag

			scanScriptStrings(s, 0, true, want, &out)
		}},
		"unclosed window.open": {repeat("window.open(x "), 500, func(s string) {
			scanJSWindowOpen(&FileContext{Path: "a.cfm", Content: []byte(s)}, s, 0)
		}},
		"form, bracket in a value": {func(n int) string {
			return strings.Repeat(`<input a=">"`, n)
		}, 3000, func(s string) { formFields(s, nil) }},
		"form, broken tags": {repeat(`<input '>`), 1000, func(s string) { formFields(s, nil) }},
		"wrappers in a long expression": {repeat("encodeForHTML(a) & "), 500, func(s string) {
			maskSafeWrapperCalls(s, []string{"encodeforhtml"})
		}},
		"many directives": {func(n int) string {
			return strings.Repeat("x = 1; // cflint ignore:A\n", n)
		}, 1000, func(s string) {
			sup := ParseSuppressions(s)
			for line := range strings.Count(s, "\n") {
				sup.IsSuppressed(line+1, "A")
			}
		}},
		"directives above tags": {func(n int) string {
			return strings.Repeat("<!--- @CFLintIgnore A --->\n<cfoutput>\n</cfoutput>\n", n)
		}, 500, func(s string) { ParseSuppressions(s) }},
		"certain spans": {func(n int) string { return strings.Repeat("x", n) }, 2000, func(s string) {
			spans := make(certainSpans, len(s))
			for i := range spans {
				spans[i] = byteSpan{from: 2 * i, to: 2*i + 1}
			}

			for i := range len(s) {
				spans.contains(2 * i)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			assertLinearScaling(t, tc.input(tc.small), tc.input(tc.small*8), tc.run)
		})
	}
}
