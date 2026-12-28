package server

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// templatePathCtx is the template path a cursor is in: what is written of it,
// folder up to its last "/" and the name being typed after it.
type templatePathCtx struct {
	ok           bool
	folder, name string
}

// templatePathContext reports whether the cursor is in the path of a template
// that is run: `<cfinclude template="…">`, `<cfmodule template="…">`,
// `include "…"` and `cfinclude( template="…" )`.
func (s *Server) templatePathContext(content string, params *protocol.CompletionParams, cc *completionContext) templatePathCtx {
	line := int(params.Position.Line)

	var (
		written string
		ok      bool
	)

	switch {
	case cc.inScriptRegion:
		before := parser.LineTextAt(content, line)
		before = before[:min(cc.char, len(before))]

		open, _ := openStringQuoteOnLine(before)
		if open < 0 {
			return templatePathCtx{}
		}

		pr := s.parseResultOf(params.TextDocument.URI)
		if pr == nil {
			return templatePathCtx{}
		}

		tag, inTag := parser.ScriptTagAttrAt(pr.RegionsOf(content), lineStartOffset(content, line)+cc.char)
		written, ok = before[open+1:], inTag && takesTemplate(tag.Tag, tag.Value)
	case cc.inAttrValue && takesTemplate(cc.tagName, parser.FindCurrentAttr(content, line, cc.char)):
		text := parser.TextBeforeCursor(content, line, cc.char)
		written, ok = openQuotePrefix(text[max(0, strings.LastIndexByte(text, '<')):])
	}

	if !ok || strings.ContainsAny(written, "#\n") {
		return templatePathCtx{}
	}

	at := strings.LastIndexAny(written, "/\\") + 1

	return templatePathCtx{ok: true, folder: written[:at], name: written[at:]}
}

// takesTemplate reports whether attribute attr of tag, written in script or as
// a tag, is the path of a template.
func takesTemplate(tag, attr string) bool {
	if !strings.EqualFold(attr, "template") {
		return false
	}

	switch strings.TrimPrefix(strings.ToLower(tag), "cf") {
	case "include", "module":
		return true
	default:
		return false
	}
}

// templatePathItems offers the templates and folders that the path in ctx can
// go on to, replacing the name being typed. A folder is written without its
// "/", which asks for what is in it once typed.
func (s *Server) templatePathItems(params *protocol.CompletionParams, content string, ctx templatePathCtx) []protocol.CompletionItem {
	page := cfpath.FromURI(string(params.TextDocument.URI))
	pos := params.Position

	line := parser.LineTextAt(content, int(pos.Line))
	from := protocol.Position{Line: pos.Line, Character: lineCol(line, byteCol(content, int(pos.Line), pos.Character)-len(ctx.name))}

	entries := s.getResolver().TemplateEntries(ctx.folder, filepath.Dir(page))
	items := make([]protocol.CompletionItem, 0, len(entries))

	for _, e := range entries {
		if e.Path != "" && cfpath.SamePath(e.Path, page) {
			continue
		}

		item := protocol.CompletionItem{
			Label:    e.Name,
			Kind:     protocol.CompletionItemKindFile,
			SortText: optStr(SortProperties + "1" + e.Name),
			TextEdit: &protocol.TextEdit{Range: protocol.Range{Start: from, End: pos}, NewText: e.Name},
		}

		if e.Dir {
			item.Kind = protocol.CompletionItemKindFolder
			item.SortText = optStr(SortProperties + "0" + e.Name)
		}

		items = append(items, item)
	}

	return items
}
