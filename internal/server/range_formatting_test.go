package server

import (
	"context"
	"encoding/json/v2"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/textdiff"
)

// applyEdits applies LSP text edits the way a client does: all coordinates
// refer to the original document, so they are applied back to front.
func applyEdits(t *testing.T, content string, edits []protocol.TextEdit) string {
	t.Helper()

	lines := strings.Split(content, "\n")

	ordered := append([]protocol.TextEdit(nil), edits...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Range.Start.Line > ordered[j].Range.Start.Line
	})

	for _, e := range ordered {
		start, end := int(e.Range.Start.Line), int(e.Range.End.Line)
		if start > len(lines) || end > len(lines) || start > end {
			t.Fatalf("edit %+v is out of bounds for a %d-line document", e.Range, len(lines))
		}

		var repl []string
		if e.NewText != "" {
			repl = strings.Split(strings.TrimSuffix(e.NewText, "\n"), "\n")
		}

		lines = slices.Concat(lines[:start], repl, lines[end:])
	}

	return strings.Join(lines, "\n")
}

// assertNoOverlap pins the protocol requirement the coalescing step exists for.
func assertNoOverlap(t *testing.T, edits []protocol.TextEdit) {
	t.Helper()

	for i := 1; i < len(edits); i++ {
		prev, cur := edits[i-1].Range, edits[i].Range
		if cur.Start.Line < prev.End.Line || (cur.Start.Line == prev.End.Line && prev.End.Line == prev.Start.Line) {
			t.Errorf("edits %d and %d overlap or share a position: %+v then %+v", i-1, i, prev, cur)
		}
	}
}

const rangeSrc = `component {
function alpha() {
x = 1;
}
    function beta( a,b,c ) {
            y = 2;
    }
function gamma() {
z = 3;
}
}
`

func formatWhole(t *testing.T, content string) string {
	t.Helper()

	out, err := formatDocument(content, protocol.FormattingOptions{InsertSpaces: false, TabSize: 4}, new(resolvedFormatting()))
	if err != nil {
		t.Fatalf("format error: %v", err)
	}

	return out
}

// TestRangeFormattingWholeDocumentMatchesDocumentFormatting is the property the
// whole design rests on. Selecting everything and formatting the selection must
// give byte-for-byte what format-on-save gives, or the two commands disagree
// and repeated use of one undoes the other.
func TestRangeFormattingWholeDocumentMatchesDocumentFormatting(t *testing.T) {
	want := formatWhole(t, rangeSrc)

	lines := strings.Split(rangeSrc, "\n")
	edits := rangeEdits(rangeSrc, want, 0, len(lines)-1)

	assertNoOverlap(t, edits)

	if got := applyEdits(t, rangeSrc, edits); got != want {
		t.Errorf("applying whole-document range edits gave:\n%q\nwant:\n%q", got, want)
	}
}

// TestRangeFormattingLeavesLinesOutsideTheRangeAlone is the other half: what is
// not selected must come back byte-identical, including its indentation.
func TestRangeFormattingLeavesLinesOutsideTheRangeAlone(t *testing.T) {
	formatted := formatWhole(t, rangeSrc)

	// Lines 4-6 are the misindented `beta` function.
	edits := rangeEdits(rangeSrc, formatted, 4, 6)
	assertNoOverlap(t, edits)

	got := strings.Split(applyEdits(t, rangeSrc, edits), "\n")
	src := strings.Split(rangeSrc, "\n")

	// Everything before the selection is untouched and still at its original
	// index, because no edit may start before it.
	for i := range 4 {
		if got[i] != src[i] {
			t.Errorf("line %d changed outside the selection: %q -> %q", i, src[i], got[i])
		}
	}

	// `function gamma() {` and everything after it kept its original text —
	// found by value, since the selection changed how many lines precede it.
	for _, want := range src[7:] {
		if want == "" {
			continue
		}

		if !containsLine(got, want) {
			t.Errorf("line %q was reformatted despite being outside the selection", want)
		}
	}
}

// TestRangeFormattingFormatsTheSelectedLines: the point of the feature.
func TestRangeFormattingFormatsTheSelectedLines(t *testing.T) {
	formatted := formatWhole(t, rangeSrc)

	edits := rangeEdits(rangeSrc, formatted, 4, 6)
	if len(edits) == 0 {
		t.Fatal("no edits for a selection over a misindented function")
	}

	got := applyEdits(t, rangeSrc, edits)

	if containsLine(strings.Split(got, "\n"), "    function beta( a,b,c ) {") {
		t.Error("the selected line kept its original formatting")
	}

	if !containsLine(strings.Split(got, "\n"), "\t\ty = 2;") {
		t.Errorf("the selected body was not reindented; got:\n%s", got)
	}
}

// TestRangeFormattingOnCleanLinesIsANoOp: a selection over already-formatted
// lines returns nothing, even though the rest of the document is a mess.
func TestRangeFormattingOnCleanLinesIsANoOp(t *testing.T) {
	src := "component {\n\n\tfunction alpha() {\n\n\t\tx = 1;\n\n\t}\n\nfunction beta() {\ny = 2;\n}\n}\n"
	formatted := formatWhole(t, src)

	if edits := rangeEdits(src, formatted, 2, 6); len(edits) != 0 {
		t.Errorf("got %d edits for an already-formatted selection: %+v", len(edits), edits)
	}

	// The control: the messy part of the same document does produce edits, so
	// the assertion above is not passing because nothing ever produces edits.
	if edits := rangeEdits(src, formatted, 8, 10); len(edits) == 0 {
		t.Error("no edits for the misformatted part of the same document")
	}
}

// TestRangeFormattingIdenticalDocumentReturnsNoEdits covers the early exit.
func TestRangeFormattingIdenticalDocumentReturnsNoEdits(t *testing.T) {
	clean := formatWhole(t, rangeSrc)
	if edits := rangeEdits(clean, clean, 0, 99); len(edits) != 0 {
		t.Errorf("got %d edits for an unchanged document", len(edits))
	}
}

func TestLineSpan(t *testing.T) {
	cases := []struct {
		name                string
		r                   protocol.Range
		wantFirst, wantLast int
	}{
		{
			"a whole-line selection ends at the start of the next line",
			protocol.Range{Start: protocol.Position{Line: 3}, End: protocol.Position{Line: 6}},
			3, 5,
		},
		{
			"a selection ending mid-line takes that line whole",
			protocol.Range{Start: protocol.Position{Line: 3}, End: protocol.Position{Line: 6, Character: 4}},
			3, 6,
		},
		{
			"a selection starting mid-line takes that line whole",
			protocol.Range{Start: protocol.Position{Line: 3, Character: 7}, End: protocol.Position{Line: 4, Character: 2}},
			3, 4,
		},
		{
			"a caret with no selection is one line",
			protocol.Range{Start: protocol.Position{Line: 3, Character: 2}, End: protocol.Position{Line: 3, Character: 2}},
			3, 3,
		},
		{
			"one whole line selected",
			protocol.Range{Start: protocol.Position{Line: 3}, End: protocol.Position{Line: 4}},
			3, 3,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first, last := lineSpan(tc.r)
			if first != tc.wantFirst || last != tc.wantLast {
				t.Errorf("lineSpan = (%d, %d), want (%d, %d)", first, last, tc.wantFirst, tc.wantLast)
			}
		})
	}
}

func containsLine(lines []string, want string) bool {
	return slices.Contains(lines, want)
}

// TestRangeFormattingCoalesceIsLinear pins the cost of merging touching edits.
//
// The obvious spelling of coalesce copies the whole accumulated slice on every
// merge, which is quadratic. It is invisible on a small file and not at all
// invisible on a large one: a whole-document format merges every changed line
// into a single edit, and on the corpus that reached 13.9 GB and was killed.
//
// Measured by allocation rather than by wall clock, which is what makes the
// difference a hard number rather than a flaky timeout: linear coalescing of n
// merges allocates O(n) strings, quadratic allocates O(n²).
func TestRangeFormattingCoalesceIsLinear(t *testing.T) {
	const n = 4000

	edits := make([]lineEdit, 0, n)
	for i := range n {
		edits = append(edits, lineEdit{aStart: i, aEnd: i + 1, lines: []string{"x"}})
	}

	var before, after runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&before)

	merged := coalesce(edits)

	runtime.ReadMemStats(&after)

	if len(merged) != 1 || len(merged[0].lines) != n {
		t.Fatalf("coalesce produced %d edits holding %d lines, want 1 holding %d", len(merged), len(merged[0].lines), n)
	}

	// A linear merge copies each line a small constant number of times. The
	// quadratic one copies ~n²/2 = 8M string headers, two orders of magnitude
	// past this bound whatever the allocator is doing.
	const limit = 100 * n * 16

	if grew := after.TotalAlloc - before.TotalAlloc; grew > limit {
		t.Errorf("coalescing %d edits allocated %d bytes, want under %d — the merge is quadratic", n, grew, limit)
	}
}

// TestRangesFormattingIsEachRangeFormatted: formatting several ranges at once
// gives what formatting each of them alone gives, for every pair of separate
// spans of the document, and never touches a line outside them.
func TestRangesFormattingIsEachRangeFormatted(t *testing.T) {
	formatted := formatWhole(t, rangeSrc)
	src := strings.Split(rangeSrc, "\n")
	n := len(src)

	for a1 := range n {
		for a2 := a1; a2 < n; a2++ {
			for b1 := a2 + 1; b1 < n; b1++ {
				for b2 := b1; b2 < n; b2++ {
					both := rangesEdits(rangeSrc, formatted, nil, []lineRange{{a1, a2}, {b1, b2}})
					assertNoOverlap(t, both)

					separate := slices.Concat(rangeEdits(rangeSrc, formatted, a1, a2), rangeEdits(rangeSrc, formatted, b1, b2))

					if got, want := applyEdits(t, rangeSrc, both), applyEdits(t, rangeSrc, separate); got != want {
						t.Fatalf("ranges %d-%d and %d-%d gave:\n%s\nwant:\n%s", a1, a2, b1, b2, got, want)
					}
				}
			}
		}
	}
}

// TestRangesFormattingRequestLeavesTheGapAlone: through the handler, the
// alpha and gamma functions are formatted and the misindented beta between
// them is not.
func TestRangesFormattingRequestLeavesTheGapAlone(t *testing.T) {
	s := newTestServer()
	s.Formatting = resolvedFormatting()
	s.Formatting.Enabled = true

	docURI := uri.File("/ws/Ranges.cfc")
	s.setDocument(docURI, rangeSrc)

	raw, err := json.Marshal(protocol.DocumentRangesFormattingParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Ranges: []protocol.Range{
			{Start: protocol.Position{Line: 1}, End: protocol.Position{Line: 4}},
			{Start: protocol.Position{Line: 7}, End: protocol.Position{Line: 10}},
		},
		Options: protocol.FormattingOptions{TabSize: 4},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.handleRangesFormatting(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}

	edits, _ := res.([]protocol.TextEdit)
	if len(edits) == 0 {
		t.Fatalf("no edits: %#v", res)
	}

	got := applyEdits(t, rangeSrc, edits)
	src := strings.Split(rangeSrc, "\n")

	// beta, outside both ranges, keeps its lines as they were, one after
	// the other.
	if !strings.Contains(got, strings.Join(src[4:7], "\n")) {
		t.Errorf("beta changed:\n%s", got)
	}

	for _, line := range []int{2, 8} {
		if containsLine(strings.Split(got, "\n"), src[line]) {
			t.Errorf("line %d, %q, inside a range, was not formatted:\n%s", line, src[line], got)
		}
	}
}

// TestRangeFormattingKeepsTheCode: the diff can pair a line with another like
// it, a blank one above all, and a selection holding only half of the change
// then deleted code or wrote it twice. Selecting the blank line above the first
// of these pasted a second copy of what follows it.
func TestRangeFormattingKeepsTheCode(t *testing.T) {
	code := func(s string) string { return strings.Join(strings.Fields(strings.ReplaceAll(s, ";", "")), "") }

	for _, src := range []string{
		"\n\t\tpool = {\n}\n",
		"\n\t\t\t\texpect(r.controller).toBe(\"pages\");\n}\n",
		"component {\n\n\tfunction f(){\n\n\t\tvar m = {\n\t\t\ta : { x : 1,\n\n\t\t\ty : 2 },\n\t\t\tb : { x : 1,\n\n\t\t\ty : 2 }\n\t\t};\n\n\n\t\treturn m;\n\t}\n\tfunction g(){\n\t\treturn 1;\n\n\t}\n}\n",
	} {
		cfg := newTestServer().Formatting

		formatted, err := formatDocument(src, protocol.FormattingOptions{TabSize: 4}, &cfg)
		if err != nil {
			t.Fatal(err)
		}

		if code(formatted) != code(src) {
			t.Fatalf("formatting the document changes its code:\n%s", formatted)
		}

		lines := strings.Count(src, "\n") + 1

		for first := range lines {
			for last := first; last < lines; last++ {
				edits := rangesEdits(src, formatted, nil, []lineRange{{first, last}})
				assertNoOverlap(t, edits)

				if got := applyEdits(t, src, edits); code(got) != code(src) {
					t.Errorf("formatting lines %d to %d changes the code of\n%s\nto\n%s", first, last, src, got)
				}
			}
		}
	}
}

func TestWholeHunks(t *testing.T) {
	for _, c := range []struct {
		name     string
		src, dst []string
		hunks    []textdiff.Hunk
		want     int
	}{
		{"changes that keep their code stay apart", []string{"f( a )", "x", "g( b )"}, []string{"f(a);", "x", "g(b);"}, []textdiff.Hunk{{AStart: 0, AEnd: 1, BStart: 0, BEnd: 1}, {AStart: 2, AEnd: 3, BStart: 2, BEnd: 3}}, 2},
		{"a line gone from one and back in the next", []string{"a", "b", "a"}, []string{"b", "a", "a"}, []textdiff.Hunk{{AStart: 0, AEnd: 1}, {AStart: 2, AEnd: 2, BStart: 1, BEnd: 2}}, 1},
		{"braces added around a statement", []string{"if ( a )", "b()", "c()"}, []string{"if (a) {", "b()", "}", "c();"}, []textdiff.Hunk{{AStart: 0, AEnd: 1, BStart: 0, BEnd: 1}, {AStart: 2, AEnd: 2, BStart: 2, BEnd: 3}, {AStart: 2, AEnd: 3, BStart: 3, BEnd: 4}}, 2},
	} {
		if got := wholeHunks(c.hunks, c.src, c.dst); len(got) != c.want {
			t.Errorf("%s: %+v, want %d hunks", c.name, got, c.want)
		}
	}
}

func TestRangeFormattingToTheEndOfAFileWithNoLineBreak(t *testing.T) {
	const src = "<cfset  a  =  1>"

	edits := rangesEdits(src, "<cfset a = 1 />\n", nil, []lineRange{{0, 0}})
	if len(edits) != 1 || edits[0].NewText != "<cfset a = 1 />\n" {
		t.Errorf("edits = %+v, want the line and one line break", edits)
	}
}

// The formatter moves the body of a <script>, and a comment, as one. A
// selection holding part of one moved those lines alone, and formatting the
// document afterwards kept them out of step.
func TestRangeFormattingMovesABlockWholeOrNotAtAll(t *testing.T) {
	const src = "<cfoutput>\n<div>\n<script>\nvar a = {\n    b: 1,\n\n    c: 2\n};\n<cfif q>\n  go( a );\n</cfif>\n</script>\n" +
		"<!---\none\n  two\n\nthree\n--->\n<!--- <cfset x = 1>\n<cfset y = 2> --->\n<style>\na {\n  color: red;\n}\n</style>\n<p>x</p>\n</div>\n</cfoutput>\n"

	s := newTestServer()
	s.Formatting.Enabled = true
	doc := uri.URI("file:///w/a.cfm")

	want := formatWhole(t, src)
	lines := strings.Count(src, "\n")

	for first := range lines {
		for last := first; last < lines; last++ {
			openDoc(t, s, doc, src)

			got, err := s.formatRanges(t.Context(), doc, []protocol.Range{{
				Start: protocol.Position{Line: conv.Uint32(first)},
				End:   protocol.Position{Line: conv.Uint32(last), Character: 1},
			}}, protocol.FormattingOptions{TabSize: 4})
			if err != nil {
				t.Fatal(err)
			}

			edits, ok := got.([]protocol.TextEdit)
			if !ok {
				t.Fatalf("%T", got)
			}

			assertNoOverlap(t, edits)

			if after := formatWhole(t, applyEdits(t, src, edits)); after != want {
				t.Fatalf("lines %d to %d, then the document:\n%s\nwant\n%s", first+1, last+1, after, want)
			}
		}
	}
}
