package server

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// stubPlan is the refactor actions offered for one version of a document,
// before their edits are made: where the stubs go (the end of the component's
// body, written as tags or script) and, for each action, its title and stubs.
//
// Making an edit is a scan of the file (its indentation and its line table),
// and an Application.cfc that declares no events is offered a dozen actions on
// every cursor move. A client that resolves an action's edit lazily is sent
// the titles alone, and the edit of the one action it runs is made then
// (handleCodeActionResolve); any other client is sent every edit up front.
type stubPlan struct {
	end     int
	tags    bool
	actions []stubAction
}

// stubAction is one refactor action of a stubPlan.
type stubAction struct {
	title string
	stubs []lifecycleStub
}

func (p *stubPlan) add(title string, stubs []lifecycleStub) {
	p.actions = append(p.actions, stubAction{title: title, stubs: stubs})
}

// codeActionData is what a code action sent without its edit carries, for
// codeAction/resolve to find it again.
type codeActionData struct {
	URI   uri.URI `json:"uri"`
	Title string  `json:"title"`
}

// stubPlans is the refactor actions offered for content at the range at.
func (s *Server) stubPlans(docURI uri.URI, content string, at protocol.Range) []stubPlan {
	return []stubPlan{s.lifecyclePlan(docURI, content, at), s.implementsPlan(docURI, content, at)}
}

// refactorActions is the refactor code actions offered for content at the
// range at, each with its edit or, when the client resolves edits, with the
// data that finds it again.
func (s *Server) refactorActions(docURI uri.URI, content string, at protocol.Range) []protocol.CodeAction {
	var out []protocol.CodeAction

	for _, plan := range s.stubPlans(docURI, content, at) {
		for _, a := range plan.actions {
			kind := protocol.CodeActionKindRefactor
			action := protocol.CodeAction{Title: a.title, Kind: &kind}

			if s.codeActionResolve {
				action.Data = lspAnyArgs(codeActionData{URI: docURI, Title: a.title})[0]
			} else {
				action.Edit = s.stubEdit(docURI, content, plan, a)
			}

			out = append(out, action)
		}
	}

	return out
}

// stubEdit is the edit of one action of plan, made for content.
func (s *Server) stubEdit(docURI uri.URI, content string, plan stubPlan, a stubAction) *protocol.WorkspaceEdit {
	edit := insertStubs(content, plan.end, plan.tags, a.stubs)

	// A document that ends its lines with a bare \r is written to as it
	// writes them: an edit must not put line feeds into it.
	s.mu.RLock()
	crOnly := s.crOnlyDocs[docURI]
	s.mu.RUnlock()

	if crOnly {
		edit.NewText = strings.ReplaceAll(edit.NewText, "\n", "\r")
	}

	return s.documentEdit(docURI, []protocol.TextEdit{edit})
}

// handleCodeActionResolve fills in the edit of a refactor action sent without
// it. The action is found again by its title among those the document's text
// offers now, anywhere in it, and its edit is made for that text: an action
// the text no longer offers (the method was written by hand meanwhile) comes
// back as it was sent, with no edit to apply.
func (s *Server) handleCodeActionResolve(_ context.Context, rawParams []byte) (any, error) {
	var action protocol.CodeAction
	if err := json.Unmarshal(rawParams, &action); err != nil {
		return nil, err
	}

	var data codeActionData
	if len(action.Data) == 0 || json.Unmarshal(action.Data, &data) != nil || data.URI == "" || action.Edit != nil {
		return action, nil
	}

	if _, open := s.getDocument(data.URI); !open {
		return action, nil
	}

	defer s.lockDocOnly(data.URI)()

	content, ok := s.getDocument(data.URI)
	if !ok {
		return action, nil
	}

	whole := protocol.Range{End: protocol.Position{Line: conv.Uint32(strings.Count(content, "\n"))}}

	for _, plan := range s.stubPlans(data.URI, content, whole) {
		if i := slices.IndexFunc(plan.actions, func(a stubAction) bool { return a.title == data.Title }); i >= 0 {
			action.Edit = s.stubEdit(data.URI, content, plan, plan.actions[i])

			return action, nil
		}
	}

	return action, nil
}

// codeActionProvider advertises codeAction/resolve to a client that uses it.
func (s *Server) codeActionProvider() protocol.CodeActionProvider {
	if !s.codeActionResolve {
		return protocol.Boolean(true)
	}

	return &protocol.CodeActionOptions{ResolveProvider: trueOrOmitted(true)}
}

// clientResolvesCodeActionEdits reports whether the client resolves a code
// action's edit lazily, and keeps the data that finds it again.
func clientResolvesCodeActionEdits(caps protocol.ClientCapabilities) bool {
	td := caps.TextDocument
	if td == nil || td.CodeAction == nil || td.CodeAction.DataSupport == nil || !*td.CodeAction.DataSupport {
		return false
	}

	return slices.Contains(td.CodeAction.ResolveSupport.Properties, "edit")
}
