package server

import (
	"context"
	"path/filepath"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func resolveInlayHint(t *testing.T, s *Server, h *protocol.InlayHint) protocol.InlayHint {
	t.Helper()

	got, err := s.handleInlayHintResolve(context.Background(), mustJSON(t, h))
	if err != nil {
		t.Fatal(err)
	}

	resolved, ok := got.(protocol.InlayHint)
	if !ok {
		t.Fatalf("resolve answered %#v", got)
	}

	return resolved
}

func tooltipText(h *protocol.InlayHint) string {
	m, _ := h.Tooltip.(*protocol.MarkupContent)
	if m == nil {
		return ""
	}

	return m.Value
}

// A parameter hint shows on hover the parameter as it is declared, its type,
// default and hint, and a built-in's parameter its description.
func TestAParameterHintsTooltipIsTheParameter(t *testing.T) {
	dir := t.TempDir()
	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.Features.InlayHints = true

	page := uri.File(filepath.Join(dir, "index.cfm"))
	openDoc(t, s, page, "<cffunction name=\"greet\">\n"+
		"\t<cfargument name=\"name\" type=\"string\" required=\"true\" hint=\"Who to greet\">\n"+
		"\t<cfargument name=\"times\" type=\"numeric\" default=\"1\">\n"+
		"</cffunction>\n"+
		"<cfscript>\n"+
		"greet(\"Ada\", 3);\n"+
		"mid(\"hello\", 1, 3);\n"+
		"</cfscript>\n")

	hints := inlayHints(t, s, page, wholeDocument)
	if len(hints) != 5 {
		t.Fatalf("%d hints, want 5: %+v", len(hints), hints)
	}

	if got, want := tooltipText(&hints[0]), "```cfml\nrequired string name\n```\n\nWho to greet"; got != want {
		t.Errorf("name's tooltip %q, want %q", got, want)
	}

	if got, want := tooltipText(&hints[1]), "```cfml\nnumeric times = 1\n```"; got != want {
		t.Errorf("times' tooltip %q, want %q", got, want)
	}

	if tooltipText(&hints[2]) == "" || hints[2].Data != nil {
		t.Errorf("a built-in's parameter hint %+v, want its tooltip and no data", hints[2])
	}
}

// A client that resolves tooltips is sent the hints without them, and each
// resolves to the tooltip any other client is sent up front. A hint the text
// no longer makes resolves to itself.
func TestAParameterHintsTooltipResolvesLazily(t *testing.T) {
	dir := t.TempDir()
	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.Features.InlayHints = true

	page := uri.File(filepath.Join(dir, "index.cfm"))
	openDoc(t, s, page, "<cfscript>\n"+
		"function greet(required string name, numeric times = 1) {}\n"+
		"greet(\"Ada\", 3);\n"+
		"x = mid(\"hello\", 1, 3);\n"+
		"</cfscript>\n")

	eager := inlayHints(t, s, page, wholeDocument)

	s.inlayHintResolve = true

	opts, ok := s.capabilities().InlayHintProvider.(*protocol.InlayHintOptions)
	if !ok || opts.ResolveProvider == nil || !*opts.ResolveProvider {
		t.Fatalf("InlayHintProvider %#v, want resolveProvider", s.capabilities().InlayHintProvider)
	}

	lazy := inlayHints(t, s, page, wholeDocument)
	if len(lazy) != len(eager) || len(lazy) != 5 {
		t.Fatalf("%d lazy hints and %d eager, want 5 of each", len(lazy), len(eager))
	}

	for i, h := range lazy {
		if h.Tooltip != nil || h.Data == nil {
			t.Fatalf("lazy hint %d %+v, want data and no tooltip", i, h)
		}

		// Sent over the wire as a client sends it back.
		if got, want := tooltipText(new(resolveInlayHint(t, s, &h))), tooltipText(&eager[i]); got != want || got == "" {
			t.Errorf("hint %d resolved to %q, want %q", i, got, want)
		}
	}

	moved := lazy[0]
	moved.Position.Line = 0

	if got := resolveInlayHint(t, s, &moved); got.Tooltip != nil {
		t.Errorf("a hint the text does not make resolved to %q", tooltipText(&got))
	}

	// The component path hint is not deferred: it has nothing to resolve.
	plain := protocol.InlayHint{Position: protocol.Position{Line: 1}, Label: protocol.String("Path: (x)"), Tooltip: protocol.String("t")}
	if got := resolveInlayHint(t, s, &plain); got.Tooltip == nil {
		t.Error("resolving a hint with its tooltip lost it")
	}
}

// Only a client that names tooltip among the properties it resolves is sent
// hints without one.
func TestInlayHintResolveFollowsTheClient(t *testing.T) {
	caps := func(props ...string) protocol.ClientCapabilities {
		return protocol.ClientCapabilities{TextDocument: &protocol.TextDocumentClientCapabilities{
			InlayHint: &protocol.InlayHintClientCapabilities{ResolveSupport: protocol.ClientInlayHintResolveOptions{Properties: props}},
		}}
	}

	if clientResolvesInlayHintTooltips(protocol.ClientCapabilities{}) || clientResolvesInlayHintTooltips(caps("label.location")) {
		t.Error("a client that does not resolve tooltips was taken to")
	}

	if !clientResolvesInlayHintTooltips(caps("tooltip", "textEdits")) {
		t.Error("a client that resolves tooltips was not taken to")
	}
}
