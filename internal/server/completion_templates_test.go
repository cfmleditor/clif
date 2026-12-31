package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
)

// templateFixture is a site whose pages, mappings and admin folder share names.
func templateFixture(t *testing.T) (string, *Server) {
	t.Helper()

	root := t.TempDir()

	for name, text := range map[string]string{
		"Application.cfc":              `component { this.mappings[ "/shared/ui" ] = expandPath( "/lib/ui" ); this.mappings[ "/m" ] = expandPath( "/models" ); }`,
		"header.cfm":                   "root",
		"views/list.cfm":               "x",
		"views/list.cfc":               "component {}",
		"views/logo.png":               "x",
		"views/.hidden.cfm":            "x",
		"views/parts/row.cfm":          "x",
		"admin/header.cfm":             "admin",
		"admin/page.cfm":               "",
		"admin/page.cfc":               "component {}",
		"lib/ui/button.cfm":            "x",
		"models/view.cfm":              "x",
		"shared/ui/shadowed.cfm":       "x",
		"admin/sub/deep.cfm":           "x",
		"admin/views/only-admin.cfm":   "x",
		"admin/\u00e9t\u00e9/juin.cfm": "x",
	} {
		writeSettingsFixture(t, root, name, text)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{root}

	return root, s
}

func TestCompletionOffersTheTemplatesAnIncludeCanName(t *testing.T) {
	root, s := templateFixture(t)

	script := func(code string) string { return "component {\n function f() {\n  " + code + "\n }\n}" }

	for _, c := range []struct{ file, src, want, not string }{
		{"page.cfm", `<cfinclude template="|">`, "header.cfm sub views", "page.cfm page.cfc abs"},
		{"page.cfm", `<cfinclude template="he|">`, "header.cfm", "abs"},
		{"page.cfm", `<cfinclude template="../|">`, "header.cfm views admin", "Application.cfc"},
		{"page.cfm", `<cfinclude template="../views/|">`, "list.cfm parts", "list.cfc logo.png .hidden.cfm header.cfm"},
		{"page.cfm", `<cfinclude template="/|">`, "header.cfm admin m shared", "page.cfm sub"},
		{"page.cfm", `<cfinclude template="/shared/|">`, "ui", "header.cfm m shared"},
		{"page.cfm", `<cfinclude template="/shared/ui/|">`, "button.cfm shadowed.cfm", ""},
		{"page.cfm", `<cfinclude template="/m/v|">`, "view.cfm", ""},
		{"page.cfm", `<cfmodule template="sub/|">`, "deep.cfm", "header.cfm"},
		{"page.cfm", `<cfmodule name="|">`, "", "header.cfm"},
		{"page.cfm", `<cfinclude template="été/|">`, "juin.cfm", ""},
		{"page.cfm", `<cfinclude template="#x#/|">`, "", "abs header.cfm"},
		{"page.cfm", `<cfinclude template="#le|#">`, "abs", "header.cfm"},
		{"page.cfm", `<a href="|">`, "", "header.cfm"},
		{"page.cfc", script(`include "|";`), "header.cfm page.cfm", "abs"},
		{"page.cfc", script(`include "../views/l|";`), "list.cfm", "list.cfc"},
		{"page.cfc", script(`include template="|";`), "header.cfm", "abs"},
		{"page.cfc", script(`cfinclude( template="sub/|" );`), "deep.cfm", "abs"},
		{"page.cfc", script(`x = "|";`), "", "header.cfm"},
		{"page.cfc", script(`x.include( "|" );`), "", "header.cfm"},
	} {
		t.Run(c.file+" "+strings.TrimSpace(c.src), func(t *testing.T) {
			at := strings.Index(c.src, "|")
			src := c.src[:at] + c.src[at+1:]
			docURI := fileuri.To(filepath.Join(root, "admin", c.file))
			openDoc(t, s, docURI, src)

			line, _ := parser.PositionAt(src, at)
			start := strings.LastIndexByte(src[:at], '\n') + 1
			pos := protocol.Position{Line: uint32(line), Character: utf16Len(src[start:at])}

			got, err := s.handleCompletion(t.Context(), makeCall(t, protocol.MethodTextDocumentCompletion, protocol.CompletionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
				Context: protocol.CompletionContext{TriggerKind: protocol.CompletionTriggerKindInvoked},
			}))
			if err != nil {
				t.Fatal(err)
			}

			list, ok := got.(*protocol.CompletionList)
			if !ok {
				t.Fatalf("completion = %T", got)
			}

			var labels []string

			for i := range list.Items {
				item := &list.Items[i]
				labels = append(labels, item.Label)

				// The name typed is replaced, what is before it kept.
				if edit, ok := item.TextEdit.(*protocol.TextEdit); ok {
					if before := src[start:at]; pos.Character-edit.Range.Start.Character != uint32(len(before)-1-strings.LastIndexAny(before, `/"`)) {
						t.Errorf("%s replaces %v of %q", item.Label, edit.Range, before)
					}
				}
			}

			for want := range strings.FieldsSeq(c.want) {
				if !slices.Contains(labels, want) {
					t.Errorf("no %s in %v", want, labels[:min(len(labels), 20)])
				}
			}

			for not := range strings.FieldsSeq(c.not) {
				if slices.Contains(labels, not) {
					t.Errorf("%s is offered", not)
				}
			}
		})
	}
}

// TestATemplatePathIsFollowedAlike: go to definition and the document's link
// open the file the resolver follows an include to.
func TestATemplatePathIsFollowedAlike(t *testing.T) {
	root, s := templateFixture(t)
	docURI := fileuri.To(filepath.Join(root, "admin", "page.cfm"))

	for path, want := range map[string]string{
		"header.cfm":              "admin/header.cfm",
		"/header.cfm":             "header.cfm",
		"../header.cfm":           "header.cfm",
		"/views/list.cfm":         "views/list.cfm",
		"/shared/ui/button.cfm":   "lib/ui/button.cfm",
		"/SHARED/UI/button.cfm":   "lib/ui/button.cfm",
		"/shared/ui/shadowed.cfm": "shared/ui/shadowed.cfm",
		"/m/view.cfm":             "models/view.cfm",
		"/sub/deep.cfm":           "admin/sub/deep.cfm",
		"/shared/uix/button.cfm":  "",
		`..\views\list.cfm`:       "views/list.cfm",
		"/views/only-admin.cfm":   "admin/views/only-admin.cfm",
		"views/parts/nothing.cfm": "",
		"/m":                      "",
	} {
		if want != "" {
			want = filepath.Join(root, filepath.FromSlash(want))
		}

		if got := s.resolveTemplatePath(path, docURI); got != want {
			t.Errorf("a link to %s opens %q, want %q", path, got, want)
		}

		if got := s.getResolver().IncludePath(path, fileuri.Path(docURI)); got != want {
			t.Errorf("an include of %s is %q, want %q", path, got, want)
		}
	}
}
