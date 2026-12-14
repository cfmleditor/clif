package server

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// inlayHintData is what a parameter hint sent without its tooltip carries,
// for inlayHint/resolve to find it again: the document; the hint's position
// and label are its own.
type inlayHintData struct {
	URI uri.URI `json:"uri"`
}

// tooltip is what a parameter hint shows on hover: the parameter as it is
// declared, `required string userId = "guest"`, and its hint or description.
func (p paramHintSpec) tooltip() protocol.InlayHintTooltip {
	var decl strings.Builder

	if p.required {
		decl.WriteString("required ")
	}

	if p.typ != "" {
		decl.WriteString(p.typ + " ")
	}

	decl.WriteString(p.name)

	if p.def != "" {
		decl.WriteString(" = " + p.def)
	}

	value := "```cfml\n" + decl.String() + "\n```"
	if doc := strings.TrimSpace(p.doc); doc != "" {
		value += "\n\n" + doc
	}

	return &protocol.MarkupContent{Kind: protocol.MarkupKindMarkdown, Value: value}
}

// handleInlayHintResolve answers inlayHint/resolve: the tooltip of a parameter hint
// sent without it. The hints are made again for the hint's position from the
// document's text as it is now, and the one at that position under the same
// label gives its tooltip. A hint the text no longer makes (the call was
// edited meanwhile) comes back as it was sent.
func (s *Server) handleInlayHintResolve(_ context.Context, rawParams []byte) (any, error) {
	var hint protocol.InlayHint
	if err := json.Unmarshal(rawParams, &hint); err != nil {
		return nil, err
	}

	var data inlayHintData
	if len(hint.Data) == 0 || json.Unmarshal(hint.Data, &data) != nil || data.URI == "" || hint.Tooltip != nil {
		return hint, nil
	}

	label, ok := hint.Label.(protocol.String)
	if !ok {
		return hint, nil
	}

	if _, open := s.getDocument(data.URI); !open {
		return hint, nil
	}

	defer s.lockDoc(data.URI)()

	content, ok := s.getDocument(data.URI)
	if !ok {
		return hint, nil
	}

	at := protocol.Range{Start: hint.Position, End: hint.Position}
	made := s.parameterInlayHints(data.URI, cfpath.FromURI(string(data.URI)), content, at, false)

	i := slices.IndexFunc(made, func(h protocol.InlayHint) bool {
		got, ok := h.Label.(protocol.String)

		return ok && got == label && h.Position == hint.Position
	})
	if i >= 0 {
		hint.Tooltip = made[i].Tooltip
	}

	return hint, nil
}

// inlayHintProvider advertises inlay hints when they are on, and
// inlayHint/resolve to a client that uses it.
func (s *Server) inlayHintProvider() protocol.InlayHintProvider {
	if !s.Features.InlayHints || !s.inlayHintResolve {
		return protocol.Boolean(s.Features.InlayHints)
	}

	return &protocol.InlayHintOptions{ResolveProvider: trueOrOmitted(true)}
}

// clientResolvesInlayHintTooltips reports whether the client resolves an
// inlay hint's tooltip lazily.
func clientResolvesInlayHintTooltips(caps protocol.ClientCapabilities) bool {
	td := caps.TextDocument
	if td == nil || td.InlayHint == nil {
		return false
	}

	return slices.Contains(td.InlayHint.ResolveSupport.Properties, "tooltip")
}
