package server

import (
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

func completionList(t *testing.T, s *Server, params []byte) *protocol.CompletionList {
	t.Helper()

	out, err := s.handleCompletion(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}

	list, ok := out.(*protocol.CompletionList)
	if !ok {
		t.Fatalf("completion answered a %T", out)
	}

	return list
}

// accepted is what stands in doc once the completion named label is accepted
// at |, by an editor that takes snippets: their stops are left as written.
func accepted(t *testing.T, s *Server, params []byte, marked, label string) string {
	t.Helper()

	list := completionList(t, s, params)

	at := strings.IndexByte(marked, '|')

	from := at
	for from > 0 && isSemIdentByte(marked[from-1]) {
		from--
	}

	for i := range list.Items {
		it := &list.Items[i]
		if it.Label != label {
			continue
		}

		text, ok := it.InsertText.Get()
		if !ok {
			text = it.Label
		}

		return marked[:from] + text + marked[at+1:]
	}

	t.Fatalf("%s: %s is not offered", marked, label)

	return ""
}

func TestCompletionRepeatsNothingWrittenAfterIt(t *testing.T) {
	const fn = "component { function getUser( required id ) {} function b() { "

	for _, c := range []struct{ file, marked, label, want string }{
		{"A.cfc", fn + "getU|( 1 ); } }", "getUser", fn + "getUser( 1 ); } }"},
		{"A.cfc", fn + "this.getU| ( 1 ); } }", "getUser", fn + "this.getUser ( 1 ); } }"},
		{"A.cfc", fn + "getU|; } }", "getUser", fn + "getUser(${1:id}); } }"},
		{"a.cfm", "<cfse| x = 1>", "cfset", "<cfset x = 1>"},
		{"a.cfm", "<cfse| save(\n x )>", "cfset", "<cfset save(\n x )>"},
		{"a.cfm", "<cfoutp|>", "cfoutput", "<cfoutput>"},
		{"a.cfm", "<cfse| x = {\n a: 1 }>", "cfset", "<cfset x = {\n a: 1 }>"},
		{"a.cfm", "<cfmai|\n\tto=\"#a#\"\n\tfrom=\"b\">", "cfmail", "<cfmail\n\tto=\"#a#\"\n\tfrom=\"b\">"},
		{"a.cfm", "<cfbrea|\n<p>x</p>", "cfbreak", "<cfbreak>\n<p>x</p>"},
	} {
		s, _, _ := calledWorkspace(t, [][2]string{{c.file, strings.Replace(c.marked, "|", "", 1)}})
		at := strings.IndexByte(c.marked, '|')
		line := strings.Count(c.marked[:at], "\n")

		var doc string
		for u := range s.documents {
			doc = string(u)
		}

		params := makeCall(t, "", map[string]any{
			"textDocument": map[string]any{"uri": doc},
			"position":     map[string]any{"line": line, "character": at - strings.LastIndexByte(c.marked[:at], '\n') - 1},
			"context":      map[string]any{"triggerKind": 1},
		})

		if got := accepted(t, s, params, c.marked, c.label); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.marked, got, c.want)
		}

		// Hoisted, an item is a snippet unless it says otherwise.
		s.completionDefaultSnippet = true

		if list := completionList(t, s, params); list.ItemDefaults != nil {
			for _, it := range list.Items {
				if text, ok := it.InsertText.Get(); !ok && it.InsertTextFormat == 0 && hasSnippetMetachar(it.Label) || strings.Contains(c.marked, "( 1") && strings.Contains(text, "($0)") {
					t.Fatalf("%s: %s is still a snippet, %q", c.marked, it.Label, text)
				}
			}
		}
	}
}

func TestPlainSnippet(t *testing.T) {
	for in, want := range map[string]string{
		"save(${1:user}, ${2:b})$0": "save(user, b)", `name="$1"`: `name=""`, `a\$b \} ${1:x\}y}`: "a$b } x}y",
		"/**\n * ${1}\n */": "/**\n * \n */", "{ $x }": "{ $x }", "": "", "$": "$", "${1:": "", `\`: `\`,
	} {
		if got := plainSnippet(in); got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
}

// A client that says what it takes and does not name snippets gets none.
func TestAClientWithoutSnippetsIsSentNone(t *testing.T) {
	yes, no := true, false

	for _, c := range []struct {
		item *protocol.ClientCompletionItemOptions
		want bool
	}{{nil, false}, {&protocol.ClientCompletionItemOptions{}, true}, {&protocol.ClientCompletionItemOptions{SnippetSupport: &no}, true}, {&protocol.ClientCompletionItemOptions{SnippetSupport: &yes}, false}} {
		caps := protocol.ClientCapabilities{TextDocument: &protocol.TextDocumentClientCapabilities{Completion: &protocol.CompletionClientCapabilities{CompletionItem: c.item}}}
		if got := clientRefusesSnippets(caps); got != c.want {
			t.Errorf("%+v: refuses %v, want %v", c.item, got, c.want)
		}
	}

	s, doc, _ := calledWorkspace(t, [][2]string{{"a.cfm", "<cfset x = 1>\n<cfmail >\n<cf\n"}})
	s.plainCompletions = true

	for line, char := range map[int]int{1: 8, 2: 3} {
		list := completionList(t, s, makeCall(t, "", map[string]any{
			"textDocument": map[string]any{"uri": doc}, "position": map[string]any{"line": line, "character": char}, "context": map[string]any{"triggerKind": 1},
		}))
		if len(list.Items) == 0 {
			t.Fatalf("nothing offered on line %d", line)
		}

		for _, it := range list.Items {
			if text, _ := it.InsertText.Get(); it.InsertTextFormat == protocol.InsertTextFormatSnippet || strings.Contains(text, "$") {
				t.Fatalf("%s is sent as a snippet: %q", it.Label, text)
			}
		}
	}
}

// CFML's own now() is not another component's method now.
func TestDefinitionOfABuiltinStaysOutOfOtherComponents(t *testing.T) {
	s, _, at := calledWorkspace(t, [][2]string{
		{"A.cfc", "component { function a() { return now(); } function b() { return elapsed(); } }"},
		{"Time.cfc", "component { function now() {} function elapsed() {} }"},
	})
	s.GlobalFunctionResolution = true

	for marked, want := range map[string]bool{"return n|ow": false, "return e|lapsed": true} {
		out, err := s.handleDefinition(t.Context(), at(marked))
		if err != nil {
			t.Fatal(err)
		}

		if got := out != nil; got != want {
			t.Errorf("%s: %v, want an answer: %v", marked, out, want)
		}
	}
}
