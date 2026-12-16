package server

import (
	"context"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func quickFixesFor(t *testing.T, s *Server, docURI uri.URI, diags []protocol.Diagnostic) []protocol.CodeAction {
	t.Helper()

	raw := makeCall(t, protocol.MethodTextDocumentCodeAction, protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Range:        diags[0].Range,
		Context: protocol.CodeActionContext{
			Diagnostics: diags,
			Only:        []protocol.CodeActionKind{protocol.CodeActionKindQuickFix},
		},
	})

	got, err := s.handleCodeAction(context.Background(), raw)
	if err != nil {
		t.Fatalf("handleCodeAction error: %v", err)
	}

	actions, _ := got.([]protocol.CodeAction)

	return actions
}

func TestCodeActionQuickFixDuplicateArgument(t *testing.T) {
	src := strings.Join([]string{
		`<cfcomponent>`,
		`	<cffunction name="f">`,
		`		<cfargument name="id">`,
		`		<cfargument name="id">`,
		`	</cffunction>`,
		`</cfcomponent>`,
	}, "\n")

	s := newTestServer()
	docURI := uri.File("/workspace/dup.cfc")
	openDoc(t, s, docURI, src)

	diag := protocol.Diagnostic{
		Range: protocol.Range{
			Start: protocol.Position{Line: 3, Character: 2},
			End:   protocol.Position{Line: 3, Character: 24},
		},
		Code: protocol.String("duplicate-argument"),
	}

	actions := quickFixesFor(t, s, docURI, []protocol.Diagnostic{diag})
	if len(actions) != 1 || actions[0].Title != "Remove duplicate <cfargument>" {
		t.Fatalf("actions = %+v, want 1 Remove duplicate <cfargument>", actions)
	}

	edits := actions[0].Edit.Changes[docURI]
	if len(edits) != 1 || edits[0].Range.Start.Line != 3 || edits[0].Range.End.Line != 4 || edits[0].NewText != "" {
		t.Fatalf("edits = %+v, want delete line 3", edits)
	}
}

func TestCodeActionQuickFixMissingVarScriptAndTag(t *testing.T) {
	src := "component {\n\tfunction f() {\n\t\tcount = 1;\n\t}\n}\n"
	s := newTestServer()
	docURI := uri.File("/workspace/mv.cfc")
	openDoc(t, s, docURI, src)

	diag := protocol.Diagnostic{
		Range: protocol.Range{
			Start: protocol.Position{Line: 2, Character: 2},
			End:   protocol.Position{Line: 2, Character: 7},
		},
		Code: protocol.String("MISSING_VAR"),
	}

	actions := quickFixesFor(t, s, docURI, []protocol.Diagnostic{diag})
	if len(actions) != 2 {
		t.Fatalf("script MISSING_VAR actions = %+v, want 2 (var + local.)", actions)
	}

	if actions[0].Edit.Changes[docURI][0].NewText != "var " || actions[1].Edit.Changes[docURI][0].NewText != "local." {
		t.Fatalf("unexpected edits: %+v", actions)
	}

	// Tag form: `<cfset total = 1>`.
	tagSrc := "<cfset total = 1>\n"
	tagURI := uri.File("/workspace/mv.cfm")
	openDoc(t, s, tagURI, tagSrc)

	tagDiag := protocol.Diagnostic{
		Range: protocol.Range{
			Start: protocol.Position{Line: 0, Character: 7},
			End:   protocol.Position{Line: 0, Character: 12},
		},
		Code: protocol.String("MISSING_VAR"),
	}

	tagActions := quickFixesFor(t, s, tagURI, []protocol.Diagnostic{tagDiag})
	if len(tagActions) != 2 || tagActions[0].Edit.Changes[tagURI][0].Range.Start.Character != 7 {
		t.Fatalf("tag MISSING_VAR actions = %+v, want 2 at col 7", tagActions)
	}
}

func TestCodeActionQuickFixSuppressLint_ContextAware(t *testing.T) {
	s := newTestServer()

	// 1. CFScript: appends ` // cflint ignore:CODE` at end of line.
	scriptSrc := "component {\n\tfunction f() {\n\t\twriteDump(x);\n\t}\n}\n"
	scriptURI := uri.File("/workspace/sup_script.cfc")
	openDoc(t, s, scriptURI, scriptSrc)

	scriptDiag := protocol.Diagnostic{
		Range:  protocol.Range{Start: protocol.Position{Line: 2, Character: 2}, End: protocol.Position{Line: 2, Character: 14}},
		Code:   protocol.String("AVOID_USING_WRITEDUMP"),
		Source: protocol.NewOptional("lint"),
	}

	actions := quickFixesFor(t, s, scriptURI, []protocol.Diagnostic{scriptDiag})
	if len(actions) != 1 || actions[0].Title != "Suppress AVOID_USING_WRITEDUMP with ignore comment" {
		t.Fatalf("script suppress actions = %+v", actions)
	}

	edits := actions[0].Edit.Changes[scriptURI]
	if len(edits) != 1 || edits[0].Range.Start.Line != 2 || edits[0].NewText != " // cflint ignore:AVOID_USING_WRITEDUMP" {
		t.Fatalf("script suppress edits = %+v", edits)
	}

	// 2. CFScript with existing `// cflint ignore:OTHER`: appends `,CODE`.
	scriptExisting := "component {\n\tfunction f() {\n\t\twriteDump(x); // cflint ignore:IMPLICIT_SCOPE\n\t}\n}\n"
	scriptExistingURI := uri.File("/workspace/sup_script_existing.cfc")
	openDoc(t, s, scriptExistingURI, scriptExisting)

	actions = quickFixesFor(t, s, scriptExistingURI, []protocol.Diagnostic{scriptDiag})
	if len(actions) != 1 || actions[0].Edit.Changes[scriptExistingURI][0].NewText != ",AVOID_USING_WRITEDUMP" {
		t.Fatalf("script existing suppress = %+v", actions)
	}

	// 3. Tag CFML / <cfquery>: inserts `<!--- @CFLintIgnore CODE --->` above SQL line with matching indentation.
	querySrc := "<cfquery name=\"q\">\n\tSELECT * FROM users WHERE id = #url.id#\n</cfquery>\n"
	queryURI := uri.File("/workspace/sup_query.cfm")
	openDoc(t, s, queryURI, querySrc)

	queryDiag := protocol.Diagnostic{
		Range:  protocol.Range{Start: protocol.Position{Line: 1, Character: 32}, End: protocol.Position{Line: 1, Character: 40}},
		Code:   protocol.String("CFQUERYPARAM_REQ"),
		Source: protocol.NewOptional("lint"),
	}

	actions = quickFixesFor(t, s, queryURI, []protocol.Diagnostic{queryDiag})
	if len(actions) != 1 {
		t.Fatalf("query suppress actions = %+v", actions)
	}

	qEdits := actions[0].Edit.Changes[queryURI]
	if len(qEdits) != 1 || qEdits[0].Range.Start.Line != 1 || qEdits[0].Range.Start.Character != 0 ||
		qEdits[0].NewText != "\t<!--- @CFLintIgnore CFQUERYPARAM_REQ --->\n" {
		t.Fatalf("query suppress edits = %+v", qEdits)
	}

	// 4. Tag CFML with existing `@CFLintIgnore` on line above: appends `,CODE`.
	tagExisting := "<cfquery name=\"q\">\n\t<!--- @CFLintIgnore SQL_SELECT_STAR --->\n\tSELECT * FROM users WHERE id = #url.id#\n</cfquery>\n"
	tagExistingURI := uri.File("/workspace/sup_tag_existing.cfm")
	openDoc(t, s, tagExistingURI, tagExisting)

	tagExistingDiag := protocol.Diagnostic{
		Range:  protocol.Range{Start: protocol.Position{Line: 2, Character: 32}, End: protocol.Position{Line: 2, Character: 40}},
		Code:   protocol.String("CFQUERYPARAM_REQ"),
		Source: protocol.NewOptional("lint"),
	}

	actions = quickFixesFor(t, s, tagExistingURI, []protocol.Diagnostic{tagExistingDiag})
	if len(actions) != 1 || actions[0].Edit.Changes[tagExistingURI][0].Range.Start.Line != 1 ||
		actions[0].Edit.Changes[tagExistingURI][0].NewText != ",CFQUERYPARAM_REQ" {
		t.Fatalf("tag existing suppress = %+v", actions)
	}

	// 5. Non-suppressible codes (PARSE_ERROR, UNUSED_SUPPRESSION) get no suppress action.
	parseDiag := protocol.Diagnostic{
		Range:  protocol.Range{Start: protocol.Position{Line: 1, Character: 0}, End: protocol.Position{Line: 1, Character: 5}},
		Code:   protocol.String("PARSE_ERROR"),
		Source: protocol.NewOptional("lint"),
	}

	if got := quickFixesFor(t, s, queryURI, []protocol.Diagnostic{parseDiag}); len(got) != 0 {
		t.Fatalf("expected no suppress action for PARSE_ERROR, got %+v", got)
	}
}
