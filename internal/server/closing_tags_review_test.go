package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"go.lsp.dev/protocol"
)

// Closing a tag that stands in another's attributes offers that tag: `</` in
// `class="<cfoutput>#x#` offered the tag around it, and never the <cfoutput>.
func TestClosingATagAmongAttributes(t *testing.T) {
	for text, want := range map[string]string{
		"<td class=\"<cfoutput>#x#</|\">a</td>":                "cfoutput",
		"<table>\n<td class='a <cfif x>b</|'>a</td>\n</table>": "cfif",
		"<option value=\"1\" <cfif x>selected</|>a</option>":   "cfif",
		"<input\n\ttype=\"checkbox\"\n\t<cfif x>checked</cf|>": "cfif",
	} {
		before, after, _ := strings.Cut(text, "|")
		line, char := cursorAfter(before)

		got := completionLabels(t, before+after, line, char, protocol.CompletionContext{
			TriggerKind: protocol.CompletionTriggerKindTriggerCharacter, TriggerCharacter: new("/"),
		})
		if len(got) == 0 || got[0] != want {
			t.Errorf("%s: %q, want %q first", text, got, want)
		}
	}
}

func cursorAfter(before string) (line, char uint32) {
	at := strings.LastIndexByte(before, '\n') + 1

	return uint32(strings.Count(before, "\n")), uint32(len(before) - at)
}

// The `>` typed at the end of a tag among another's attributes is not a second
// one for it, on whatever line the other began.
func TestTypedGtLeavesTheTagBegunAbove(t *testing.T) {
	for _, text := range []string{
		"<input type=\"checkbox\"\n\t<cfif x>checked</cfif>|>",
		"<div>\n\t<option\n\t\tvalue=\"1\"\n\t\t<cfif x>|>selected</cfif>",
		"<td class=\"a\n\t<cfif x>b</cfif>| >\">",
	} {
		before, after, _ := strings.Cut(text, "|")
		line, char := cursorAfter(before)

		if got := onTypeEdits(before+after, int(line), int(char)); len(got) != 0 {
			t.Errorf("%s: edits %+v", text, got)
		}

		if acceptDuplicateGt(before+after, int(line), int(char)+1) {
			t.Errorf("%s: its > offered for removal", text)
		}
	}

	if acceptCloseTag("<input\n\t<cfif x>checked</cfif> class=\"a\">", 1, 23) {
		t.Error("the attributes of the <input> moved into the </cfif>")
	}

	// A tag closed above leaves nothing open.
	if got := onTypeEdits("<input\n\ttype=\"a\">\n<cfset x = 1>>", 2, 13); len(got) != 1 {
		t.Errorf("a second > after a whole tag above: %+v", got)
	}
}

func TestDocBlockForAFunctionGivenToAName(t *testing.T) {
	for decl, want := range map[string][]string{
		"\nvariables.save = function( required string a, b = {} ) {\n}": {"a", "b"},
		"\nvar f = function() {}": {},
		"\nf=function(x){}":       {"x"},
	} {
		if got := docTarget(decl); got != docFunction {
			t.Errorf("%s: %s", decl, got)
		}

		if got := docFunctionArguments(decl); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", decl, got, want)
		}
	}

	for _, code := range []string{"x = 1;", "f( function( a ) {} );", "x = y.function( a );", "x = function", ""} {
		if got := docTarget(code); got != docUnknown {
			t.Errorf("%s: %s", code, got)
		}
	}
}

func TestUnclosedTagsIsLinear(t *testing.T) {
	const count = 4000

	src := strings.Repeat("<div>", count) + strings.Repeat("</span>", count) + strings.Repeat("<a ", count) +
		strings.Repeat("<cfif x>", count) + strings.Repeat("<!--- # \"", count)

	start := time.Now()
	got := unclosedTags(src, 0, 0, len(src))

	if len(got) != count*2 {
		t.Fatalf("%d unclosed tags, want %d", len(got), count*2)
	}

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("took %v", elapsed)
	}
}
