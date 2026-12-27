package server

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// inlineWorkspace writes a workspace the inline completions can be judged
// against, and starts a client that takes inline completions.
func inlineWorkspace(t *testing.T, caps map[string]any) (string, *workflowClient) {
	t.Helper()

	root := t.TempDir()

	for path, text := range map[string]string{
		"Application.cfc": "component {}",
		"services/UserService.cfc": `component {
  function find(required numeric id, boolean deep = false) {}
  function save(required user, required boolean flush) {}
  function gappy(a = 1, required b) {}
  function optional(x = 1) {}
  function fetch(required id, required boolean cache = true) {}
}`,
		"models/User.cfc":  "component {\n  function init(required name) {}\n}",
		"Base.cfc":         "component {\n  function inherited(required first) {}\n}",
		"cli/Deploy.cfc":   "component {\n  function deliver(required opts) {}\n}",
		"a/Logger.cfc":     "component {\n  function record(required msg) {}\n}",
		"b/Logger.cfc":     "component {\n  function record(required msg) {}\n}",
		"plain/Widget.cfm": "<p>not a component</p>",
	} {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	client := startWorkflowWithCapabilities(t, root, caps, protocol.MethodWindowLogMessage)
	client.waitForEvent(protocol.MethodWindowLogMessage, func(raw []byte) bool {
		return bytes.Contains(raw, []byte("indexing complete"))
	})

	return root, client
}

var inlineCaps = map[string]any{"textDocument": map[string]any{"inlineCompletion": map[string]any{}}}

func (c *workflowClient) inlineCompletion(doc protocol.TextDocumentIdentifier, line, char uint32, selected string) string {
	c.t.Helper()

	var items []protocol.InlineCompletionItem

	params := protocol.InlineCompletionParams{
		TextDocument: doc,
		Position:     protocol.Position{Line: line, Character: char},
		Context:      protocol.InlineCompletionContext{TriggerKind: 2},
	}
	params.Context.SelectedCompletionInfo.Text = selected

	c.call(protocol.MethodTextDocumentInlineCompletion, params, &items)

	switch len(items) {
	case 0:
		return ""
	case 1:
	default:
		c.t.Fatalf("got %d items, want at most 1", len(items))
	}

	item := items[0]
	if item.Range == nil || item.Range.Start != item.Range.End || item.Range.Start.Line != line || item.Range.Start.Character != char {
		c.t.Errorf("range = %v, want the cursor %d:%d", item.Range, line, char)
	}

	snippet, ok := item.InsertText.(*protocol.StringValue)
	if !ok || snippet.Kind != "snippet" {
		c.t.Fatalf("insertText = %#v, want a snippet", item.InsertText)
	}

	return snippet.Value
}

func TestInlineCompletionOffersOnlyWhatItIsSureOf(t *testing.T) {
	root, client := inlineWorkspace(t, inlineCaps)

	const page = `component extends="Base" {
  property name="svc" type="services.UserService";
  function helper(required first, required second) {}
  function run() {
    %s
  }
}`

	for _, tc := range []struct {
		name, code string
		selected   string
		want       string
	}{
		// Arguments after the call's `(`.
		{"builtin's required arguments", "x = listGetAt(|", "", "${1:list}, ${2:position})"},
		{"method of a typed receiver", "s = new services.UserService(); s.find(|);", "", "${1:id}"},
		{"method of a property", "variables.svc.save(|)", "", "${1:user}, ${2:flush}"},
		{"spaced parentheses", "svc.save( | )", "", "${1:user}, ${2:flush}"},
		{"spaced parentheses closed tight", "svc.save( |)", "", "${1:user}, ${2:flush} "},
		{"spaced and unclosed", "svc.find( |", "", "${1:id} )"},
		{"this file's function", "helper(|)", "", "${1:first}, ${2:second}"},
		{"optional ahead of required", "svc.gappy(|)", "", ""},
		{"only optional arguments", "svc.optional(|)", "", ""},
		{"required with a default", "svc.fetch(|)", "", "${1:id}"},
		{"a Java method", `md = createObject("java", "java.security.MessageDigest").getInstance("SHA-1"); md.digest(|);`, "", ""},
		{"arguments already typed", "svc.find(1|)", "", ""},
		{"text after the cursor", "svc.find(|1)", "", ""},
		{"name declared in two other files", "record(|)", "", ""},
		{"an inherited function", "inherited(|)", "", "${1:first}"},
		{"name declared in one other file", "deliver(|)", "", ""},
		{"unresolved receiver", "mystery.find(|)", "", ""},
		{"a nested call's own parenthesis", "svc.find(helper(|))", "", "${1:first}, ${2:second}"},
		{"a parenthesis inside the arguments", "svc.save(1, (|))", "", ""},
		{"a grouping parenthesis", "svc.find((|))", "", ""},
		{"a call named in a string", `helper("myhelper(|)")`, "", ""},
		{"a declaration", "private function helper(|", "", ""},
		{"a constructor", "u = new helper(|)", "", ""},
		{"the completion list is open", "svc.find(|)", "id", ""},

		// The component after `new`.
		{"a property's type", "svc = new |", "", "services.UserService()"},
		{"a scoped property's type", "variables.svc = new |;", "", "services.UserService()"},
		{"a property's type in a cfset", "<cfset svc = new |>", "", "services.UserService()"},
		{"a component named like the variable", "var user = new |", "", ""},
		{"no property of the name", "widget = new |", "", ""},
		{"text after new", "svc = new |Foo()", "", ""},
		{"a comparison, not an assignment", "ok = svc == new |", "", ""},
		{"a statement before the assignment", "if (ok) svc = new |", "", ""},
		{"no space after new", "svc = new|", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(strings.Replace(page, "%s", tc.code, 1), "|", "", 1)
			line, char := cursorPosition(t, source, tc.code)
			doc := client.open(filepath.Join(root, strings.ReplaceAll(tc.name, " ", "_")+".cfc"), source)

			if got := client.inlineCompletion(doc, line, char, tc.selected); got != tc.want {
				t.Errorf("inline completion for %q = %q, want %q", tc.code, got, tc.want)
			}
		})
	}
}

func TestInlineCompletionFillsACfinvoke(t *testing.T) {
	root, client := inlineWorkspace(t, inlineCaps)

	for _, tc := range []struct {
		name, code, want string
	}{
		{"every required argument", `<cfinvoke component="services.UserService" method="save"|>`, ` user="${1}" flush="${2}"`},
		{"after a space", `<cfinvoke component="services.UserService" method="save" |>`, `user="${1}" flush="${2}"`},
		{"one already passed", `<cfinvoke component="services.UserService" method="save"| user="#u#">`, ` flush="${1}"`},
		{"component after the method", `<cfinvoke method='find'| component='services.UserService'>`, ` id="${1}"`},
		{"component held in a variable", `<cfset s = new services.UserService()><cfinvoke component="#s#" method="find"|>`, ` id="${1}"`},
		{"one passed by a child tag", "<cfinvoke component=\"services.UserService\" method=\"save\"|>\n<cfinvokeargument name=\"User\" value=\"1\">\n</cfinvoke>", ` flush="${1}"`},
		{"a child tag commented out", "<cfinvoke component=\"services.UserService\" method=\"find\"|><!--- <cfinvokeargument name=\"id\" value=\"1\"> ---></cfinvoke>", ` id="${1}"`},
		{"the child tag of another cfinvoke", "<cfinvoke component=\"services.UserService\" method=\"find\"|>\n<cfinvoke method=\"x\"><cfinvokeargument name=\"id\" value=\"1\"></cfinvoke>", ` id="${1}"`},
		{"in a comment", `<!--- <cfinvoke component="services.UserService" method="save"| --->`, ""},
		{"argument collection", `<cfinvoke component="services.UserService" method="find"| argumentCollection="#args#">`, ""},
		{"only optional arguments", `<cfinvoke component="services.UserService" method="optional"|>`, ""},
		{"unknown method", `<cfinvoke component="services.UserService" method="nope"|>`, ""},
		{"inside the method value", `<cfinvoke component="services.UserService" method="sa|ve">`, ""},
		{"a dynamic path", `<cfinvoke component="services.#name#" method="find"|>`, ""},
		{"space around the equals", `<cfinvoke component="services.UserService" method = "find"|>`, ` id="${1}"`},
		{"an attribute ending in method", `<cfinvoke component="services.UserService" data-method="find"|>`, ""},
		{"after another attribute", `<cfinvoke component="services.UserService" method="find" returnVariable="find"|>`, ""},
		{"quotes that do not match", `<cfinvoke component="services.UserService" method='find"|>`, ""},
		{"required with a default", `<cfinvoke component="services.UserService" method="fetch"|>`, ` id="${1}"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(tc.code, "|", "", 1)
			line, char := cursorPosition(t, source, tc.code)
			doc := client.open(filepath.Join(root, strings.ReplaceAll(tc.name, " ", "_")+".cfm"), source)

			if got := client.inlineCompletion(doc, line, char, ""); got != tc.want {
				t.Errorf("inline completion for %q = %q, want %q", tc.code, got, tc.want)
			}
		})
	}
}

func TestInlineCompletionIsAdvertisedOnlyToAnEditorThatAsks(t *testing.T) {
	_, asks := inlineWorkspace(t, inlineCaps)
	if asks.capabilities.InlineCompletionProvider == nil {
		t.Error("an editor that takes inline completions was not offered them")
	}

	_, silent := inlineWorkspace(t, map[string]any{})
	if silent.capabilities.InlineCompletionProvider != nil {
		t.Errorf("an editor that never asks was offered inline completions: %#v", silent.capabilities.InlineCompletionProvider)
	}
}

func TestInlineCompletionCanBeSwitchedOff(t *testing.T) {
	s := newTestServer()
	s.inlineCompletion = true
	s.Features.InlineCompletion = false

	if p := s.inlineCompletionProvider(); p != nil {
		t.Errorf("provider = %#v with the feature off, want none", p)
	}

	if got, err := s.handleInlineCompletion(t.Context(), []byte(`{"textDocument":{"uri":"file:///x.cfm"},"position":{"line":0,"character":0},"context":{"triggerKind":1}}`)); got != nil || err != nil {
		t.Errorf("handler = %v, %v with the feature off, want nothing", got, err)
	}
}
