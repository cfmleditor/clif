package server

import (
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// A `<` in script compares. It was read as opening a tag, and up to the next
// `>` completion offered nothing, or a tag's attributes.
func TestCompletionInScriptAfterALessThan(t *testing.T) {
	const tail = "\n\t}\n}"

	for name, body := range map[string]string{
		"equal":           "for ( var i = 1; i <= 3; i++ ) {}\n\t\tto|",
		"spaced":          "if ( total < 3 ) {}\n\t\tto|",
		"against a name":  "if ( total <other ) {}\n\t\tto|",
		"then a string":   "if ( total <other ) x = \"\n\"; y = 'it';\n\t\tto|",
		"in the brackets": "if ( total <other && to|",
		"right after":     "if ( total <to|",
		"markup before":   "var s = \"<a b='\";\n\t\tto|",
	} {
		t.Run(name, func(t *testing.T) {
			src := "component {\n\tfunction f() {\n\t\tvar total = 1;\n\t\t" + body + tail
			if got := completionLabelsAt(t, uri.URI("file:///t/A.cfc"), src); !slices.Contains(got, "total") {
				t.Errorf("total is not offered; got %d items", len(got))
			}
		})
	}
}

// Tags are still offered where there are tags: in a tag file, and in a tag's
// script-like expression a comparison does not end the tag.
func TestCompletionAfterALessThanInATagFile(t *testing.T) {
	head := "<cffunction name=\"f\">\n<cfset var total = 1>\n"

	if got := completionLabelsAt(t, uri.URI("file:///t/a.cfm"), head+"<cfif total < 3 and to|"); !slices.Contains(got, "total") {
		t.Errorf("total is not offered after a comparison in a <cfif>; got %d items", len(got))
	}

	if got := completionLabelsAt(t, uri.URI("file:///t/a.cfm"), head+"<cfq|"); !slices.Contains(got, "cfquery") {
		t.Errorf("cfquery is not offered; got %d items", len(got))
	}

	if got := completionLabelsAt(t, uri.URI("file:///t/a.cfm"), "<cfscript>a = 1;</cfscript>\n<cfquery |"); !slices.ContainsFunc(got, func(l string) bool { return strings.HasPrefix(strings.ToLower(l), "datasource") }) {
		t.Errorf("datasource is not offered; got %d items", len(got))
	}
}

// `>` and `<` ask for a list as they are typed, for tags; in script that list
// would take the Enter that follows `=>`.
func TestTypingAComparisonOffersNothing(t *testing.T) {
	for _, char := range []string{"<", ">"} {
		text := "component {\n\tfunction f() {\n\t\tvar a = 1;\n\t\tb = a " + char
		ctx := protocol.CompletionContext{TriggerKind: protocol.CompletionTriggerKindTriggerCharacter, TriggerCharacter: &char}

		if got := completionLabels(t, text+"\n\t}\n}", 3, uint32(len(text)-strings.LastIndexByte(text, '\n')-1), ctx); len(got) != 0 {
			t.Errorf("%q offers %d items, want none", char, len(got))
		}
	}
}

// A callback's variables and parameters are its own.
func TestCompletionLeavesOutOtherCallbacksNames(t *testing.T) {
	head := "component {\n\tfunction f( rows ) {\n\t\tvar logBox = 1;\n\t\tlogbox = 2;\n"
	first := "\t\trows.each( function( item ) {\n\t\t\tvar inner = item.outer;@1\n\t\t} );\n"
	second := "\t\trows.map( ( row ) => {\n\t\t\tvar other = row;@2\n\t\t} );\n"
	tail := "\t\tcfquery( name=\"q\" ) {}\n\t\trows.each( () => {\n\t\t\tq.x();\n\t\t} );\n\t\tvar last = 1;@3\n\t}\n}"

	for at, want := range map[string]struct{ has, none []string }{
		"@1": {[]string{"item", "inner", "logBox", "last"}, []string{"row", "other"}},
		"@2": {[]string{"row", "other", "logBox", "last"}, []string{"item", "inner"}},
		"@3": {[]string{"logBox", "last", "rows"}, []string{"item", "inner", "row", "other"}},
	} {
		src := strings.Replace(head+first+second+tail, at, "\n|", 1)
		src = strings.NewReplacer("@1", "", "@2", "", "@3", "").Replace(src)
		got := completionLabelsAt(t, uri.URI("file:///t/A.cfc"), src)

		for _, n := range want.has {
			if !slices.Contains(got, n) {
				t.Errorf("%s: %s is not offered", at, n)
			}
		}

		for _, n := range want.none {
			if slices.Contains(got, n) {
				t.Errorf("%s: %s is offered, which is another callback's", at, n)
			}
		}

		if n := len(slices.DeleteFunc(slices.Clone(got), func(l string) bool { return !strings.EqualFold(l, "logbox") })); n != 1 {
			t.Errorf("%s: logBox is offered %d times, want once", at, n)
		}
	}
}
