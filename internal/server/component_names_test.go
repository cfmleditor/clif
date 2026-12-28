package server

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
)

// TestComponentsAreOfferedWhereOneIsNamed: `new models.` and a script
// component's `extends` offered the methods of arrays and strings.
func TestComponentsAreOfferedWhereOneIsNamed(t *testing.T) {
	root := t.TempDir()

	writeSettingsFixture(t, root, "Application.cfc", `component { this.mappings[ "/m" ] = expandPath( "/models" ); }`)
	writeSettingsFixture(t, root, "models/User.cfc", `component {}`)
	writeSettingsFixture(t, root, "models/sub/Deep.cfc", `component {}`)

	client := startWorkflowWithCapabilities(t, root, map[string]any{}, protocol.MethodWindowLogMessage)
	client.waitForEvent(protocol.MethodWindowLogMessage, func(raw []byte) bool {
		return bytes.Contains(raw, []byte("indexing complete"))
	})

	inFunction := func(code string) string { return "component {\n function f(){\n  " + code + "\n }\n}" }

	for _, tc := range []struct{ file, src, want, not string }{
		{"a.cfc", inFunction(`x = new |`), "models.User m.User", "abs append"},
		{"a.cfc", inFunction(`x = new models.|`), "models.User models.sub.Deep", "append m.User"},
		{"a.cfc", inFunction(`x = new models.U|()`), "models.User", "append models.sub.Deep"},
		{"a.cfc", inFunction(`x = new us|`), "models.User", "abs"},
		{"a.cfc", inFunction(`x = new "models.|"`), "models.User", "append"},
		{"a.cfc", inFunction(`x = createObject( "component", "m.|" )`), "m.User", "models.User"},
		{"a.cfc", inFunction(`x = createObject( "|" )`), "component java models.User", "abs"},
		{"a.cfc", inFunction(`y = isInstanceOf( x, "|" )`), "models.User", "abs"},
		{"a.cfc", inFunction(`y = isInstanceOf( "|", x )`), "", "models.User"},
		{"a.cfc", inFunction(`x = this.new.|`), "", "models.User"},
		{"a.cfc", inFunction(`x = foo( a, |b )`), "abs", "models.User numeric"},
		{"a.cfc", inFunction(`x = "new |"`), "", "models.User"},
		{"a.cfc", `component extends="|" {}`, "models.User", "abs"},
		{"a.cfc", `component hint="x" implements="m.User,models.|" {}`, "models.User", "append"},
		{"a.cfc", `component hint="|" extends="models.User" {}`, "", "models.User"},
		{"a.cfc", "component {\n function f( |a ){}\n}", "models.User numeric struct", "abs"},
		{"a.cfc", "component {\n function f( string a = left( b, 1 ), required models.| ){}\n}", "models.User", "append"},
		{"a.cfc", "component {\n function f( string | ){}\n}", "", "models.User"},
		{"a.cfc", "component {\n public |\n}", "models.User struct", "abs"},
		{"models/b.cfc", inFunction(`x = new |`), "User models.User sub.Deep", "abs"},
		{"a.cfm", `<cfset x = new |>`, "models.User", "abs"},
		{"a.cfm", `<cfargument name="a" type="|">`, "models.User numeric", "cfset"},
		{"a.cfm", `<cffunction name="a" returntype="models.|">`, "models.User", "append"},
	} {
		at := strings.Index(tc.src, "|")
		src := tc.src[:at] + tc.src[at+1:]
		doc := client.open(filepath.Join(root, filepath.FromSlash(tc.file)), src)
		line, char := parser.PositionAt(src, at)

		var list protocol.CompletionList

		client.call(protocol.MethodTextDocumentCompletion, protocol.CompletionParams{
			TextDocument: doc, Position: protocol.Position{Line: uint32(line), Character: uint32(char)},
		}, &list)

		labels := make([]string, len(list.Items))
		for i := range list.Items {
			labels[i] = list.Items[i].Label
		}

		for want := range strings.FieldsSeq(tc.want) {
			if !slices.Contains(labels, want) {
				t.Errorf("%s: no %s among %d items", tc.src, want, len(labels))
			}
		}

		for not := range strings.FieldsSeq(tc.not) {
			if slices.Contains(labels, not) {
				t.Errorf("%s: offers %s", tc.src, not)
			}
		}

		client.notify(protocol.MethodTextDocumentDidClose, protocol.DidCloseTextDocumentParams{TextDocument: doc})
	}
}

// TestTagCompletionFitsWhatIsWritten: the closing tag being typed, the
// attributes a tag has not got yet, and the values an attribute takes.
func TestTagCompletionFitsWhatIsWritten(t *testing.T) {
	for _, tc := range []struct{ src, want, not string }{
		{"<cfif a>\n</cf|", "cfif=cfif>@2", "abs"},
		{"<cfif a>\n</cf|>", "cfif=cfif>@2", "abs"},
		{"<cfif a>\n</cfo|if>", "cfif=cfif>@2", "abs"},
		{"<div>\n</|", "div", "abs"},
		{"<in|", "input", "abs"},
		{"<input |>", "type", "abs"},
		{`<cfloop array="#a#" |>`, "index", "array"},
		{`<cfloop | array="#a#">`, "index", "array"},
		{`<cfloop array|="#a#">`, "array index", ""},
		{"<cfloop |\n<cfhttp url=\"x\">", "index", "url"},
		{`<cfhttp method="|">`, "get post", "cfset"},
		{`<cffunction access="|">`, "remote", "cfset"},
		{`<cfqueryparam cfsqltype="|">`, "cf_sql_varchar", "cfset"},
	} {
		at := strings.Index(tc.src, "|")
		src := tc.src[:at] + tc.src[at+1:]
		line, char := parser.PositionAt(src, at)

		labels := map[string]string{}

		for _, item := range completeAt(t, newTestServer(), "/w/a.cfm", src, uint32(line), uint32(char)) {
			labels[item.Label] = item.Label

			if edit, ok := item.TextEdit.(*protocol.TextEdit); ok {
				labels[item.Label] += "=" + edit.NewText + "@" + string(rune('0'+edit.Range.Start.Character))
			}
		}

		for want := range strings.FieldsSeq(tc.want) {
			label, _, _ := strings.Cut(want, "=")
			if labels[label] != want {
				t.Errorf("%q: %s is %q among %d items, want %s", tc.src, label, labels[label], len(labels), want)
			}
		}

		for not := range strings.FieldsSeq(tc.not) {
			if _, ok := labels[not]; ok {
				t.Errorf("%q: offers %s", tc.src, not)
			}
		}
	}

	// The name alone where the value is already there.
	for src, want := range map[string]string{`<cfloop a="x">`: "", `<cfloop a>`: `array="$1"`} {
		for _, item := range completeAt(t, newTestServer(), "/w/a.cfm", src, 0, 9) {
			if item.Label == "array" && optVal(item.InsertText) != want {
				t.Errorf("%s inserts %q, want %q", src, optVal(item.InsertText), want)
			}
		}
	}

	// The rest of the tag is text, a `$` in it included.
	item, ok := closeTagCompletion(`<cfset x > = "$1">`, 0, 10)
	if !ok || item.InsertTextFormat != protocol.InsertTextFormatPlainText {
		t.Errorf("closing before a dollar sign inserts %+v, want plain text", item)
	}
}

// TestSelectionGrowsThroughAnExpression, from the word to the argument, the
// arguments and the statement, in a tag and in `#…#` as in script.
func TestSelectionGrowsThroughAnExpression(t *testing.T) {
	for src, want := range map[string][]string{
		`x = f( a, b|b + c, d );`:             {"bb", "bb + c", " a, bb + c, d ", "( a, bb + c, d )"},
		`x = foo.b|ar.baz;`:                   {"bar", "foo.bar"},
		`x = "a #b.c( d|e )# f";`:             {"de", " de ", "( de )", "b.c( de )", "#b.c( de )#", "a #b.c( de )# f"},
		"if ( a ) {\n\tb = |1;\n}":            {"1", "b = 1;", "\tb = 1;"},
		`<cfset x = f( a, |y )>`:              {"y", " a, y ", "( a, y )", "<cfset x = f( a, y )>"},
		`<cfif a><div class="b c|c"></cfif>`:  {"cc", "b cc", `"b cc"`, `<div class="b cc">`},
		`<cfif a><br>|text</p></cfif>`:        {"text", "<br>text</p>"},
		"f( {\n a(); b|b = 1, c = 2; } );":    {"bb", "\n a(); bb = 1, c = 2; "},
		`f( function(){ a = 1, b|b = 2; } );`: {"bb", " a = 1, bb = 2; "},
	} {
		at := strings.Index(src, "|")
		text := src[:at] + src[at+1:]
		lines := parser.NewLineTable(text)
		line, _ := parser.PositionAt(text, at)

		sel := buildSelectionChain(text, lines, newUTF16Columns(text, lines), collectSelectionSpans(regionsOf(nil, text)), at, protocol.Position{Line: uint32(line)})

		var got []string
		for p := &sel; p != nil && len(got) < len(want); p = p.Parent {
			got = append(got, text[positionToByteOffset(text, lines, p.Range.Start):positionToByteOffset(text, lines, p.Range.End)])
		}

		if !slices.Equal(got, want) {
			t.Errorf("%s\n\tgrows %q\n\twant  %q", src, got, want)
		}
	}
}

// TestARepeatedArgumentAttributeIsNoArgument: a REST function's arguments may
// each have a restArgSource.
func TestARepeatedArgumentAttributeIsNoArgument(t *testing.T) {
	for src, want := range map[string]int{
		`component { function f( required string a restArgSource="Path", numeric b restArgSource="Path" ){} }`: 0,
		`component { function f( string a = "x", User b = "x", a ){} }`:                                        1,
		`component { function f( User a, User a = "x" ){} }`:                                                   1,
	} {
		if got := structureDiagnosticsFrom(src, parser.FunctionSpansOf("/w/a.cfc", src)); len(got) != want {
			t.Errorf("%s: %v, want %d", src, got, want)
		}
	}
}
