package server

import (
	"slices"
	"strconv"
	"strings"

	"go.lsp.dev/protocol"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// Doc block completion, which the VS Code extension has as DocBlockCompletions:
//
//   - `/**` expands to a comment block for what follows it, with a placeholder
//     for the hint and a tag line for each argument of a function;
//   - inside a `/** … */`, `@` offers the attributes of the tag the comment
//     documents (cffunction, cfproperty, cfcomponent, cfinterface), and the
//     names of the function's arguments; `@arg.` offers a cfargument's
//     attributes.
//
// What the comment documents is what follows its close: a function, a property
// or a component, found by the extension's own patterns. The extension offered
// the tag completions anywhere in a component file; here the cursor must be
// inside a doc block, which is the only place a `@tag` line means anything.

type docKind int

const (
	docUnknown docKind = iota
	docFunction
	docProperty
	docComponent
	docInterface
)

func (k docKind) String() string {
	return [...]string{"unknown", "function", "property", "component", "interface"}[k]
}

// docTarget is what a doc block documents, from the text that follows it.
func docTarget(after string) docKind {
	if _, ok := docFunctionEnd(after); ok {
		return docFunction
	}

	if _, ok := docAssignedFunction(after); ok {
		return docFunction
	}

	// `abstract component`, `final property`.
	for {
		tok, end := docToken(after, lex.SkipRegexpSpace(after, 0))
		if !docIsModifier(tok) {
			break
		}

		after = after[end:]
	}

	if docPropertyStart(after) {
		return docProperty
	}

	if name, ok := docCFTagStart(after); ok {
		switch strings.ToLower(name) {
		case "function":
			return docFunction
		case "property":
			return docProperty
		case "component":
			return docComponent
		case "interface":
			return docInterface
		}
	}

	if word, ok := docComponentStart(after); ok {
		if strings.EqualFold(word, "interface") {
			return docInterface
		}

		return docComponent
	}

	return docUnknown
}

// docBlockItems answers a completion request that is for a doc block, and
// reports whether it is one.
func (s *Server) docBlockItems(content string, params *protocol.CompletionParams) ([]protocol.CompletionItem, bool) {
	line := int(params.Position.Line)
	text := parser.LineTextAt(content, line)
	col := byteCol(content, line, params.Position.Character)

	if col > len(text) {
		return nil, false
	}

	before := text[:col]

	// The extension's word range for `/**`: the cursor in it or at its end.
	for i := max(0, col-3); i <= col && i+3 <= len(text); i++ {
		if text[i:i+3] == "/**" {
			// In a string of script it is a glob's: "src/**".
			if pr := s.parseResultOf(params.TextDocument.URI); pr != nil && pr.InScript(content, line, i) && !pr.InScriptCode(content, line, i) {
				return nil, false
			}

			return s.docBlockExpansion(content, params, text, i), true
		}
	}

	if !strings.Contains(before, "@") {
		return nil, false
	}

	return s.docTagItems(content, params, before)
}

// docBlockExpansion is the `/** */` item for the `/**` at byte column start.
func (s *Server) docBlockExpansion(content string, params *protocol.CompletionParams, text string, start int) []protocol.CompletionItem {
	offset := lineStartOffset(content, int(params.Position.Line)) + start + 3
	after := strings.TrimLeft(content[offset:], " \t")

	// A block already written: its next line begins with a star.
	if next := strings.TrimLeft(after, " \t\r\n"); next != after && strings.HasPrefix(next, "*") {
		return nil
	}

	// An editor that closed the comment as it opened it leaves ` */` first.
	after = strings.TrimPrefix(after, "*/")

	pr := s.parseResultOf(params.TextDocument.URI)

	kind := docTarget(after)
	if kind == docUnknown && pr != nil && !pr.InScript(content, int(params.Position.Line), start) {
		return nil // page text
	}

	var args []string
	if kind == docFunction {
		args = docFunctionArguments(after)
	}

	snippet := buildDocBlock(kind, args, s.DocBlock)
	startChar := lineCol(text, start)

	// An editor that closed the comment as it opened it (`/** */`) leaves its
	// closer after the cursor, and the snippet brings its own.
	end := start + 3
	if rest := text[end:]; strings.HasPrefix(strings.TrimLeft(rest, " \t"), "*/") {
		end += len(rest) - len(strings.TrimLeft(rest, " \t")) + 2
	}

	return []protocol.CompletionItem{{
		Label:            "/** */",
		Kind:             protocol.CompletionItemKindSnippet,
		FilterText:       optStr("/**"),
		Documentation:    tooltip("Docblock completion"),
		InsertTextFormat: protocol.InsertTextFormatSnippet,
		TextEdit: &protocol.TextEdit{
			Range:   protocol.Range{Start: protocol.Position{Line: params.Position.Line, Character: startChar}, End: protocol.Position{Line: params.Position.Line, Character: lineCol(text, end)}},
			NewText: snippet,
		},
	}}
}

// buildDocBlock is the snippet for a doc block of kind, as the extension builds
// it: the hint a placeholder, a tag line per argument after a blank line when
// DocBlock.Gap says so, then the configured extra tags.
func buildDocBlock(kind docKind, args []string, cfg config.ResolvedDocBlock) string {
	var b strings.Builder

	n := 1

	placeholder := func(value string) {
		b.WriteString("${" + strconv.Itoa(n) + ":" + escapeSnippet(value) + "}")

		n++
	}

	b.WriteString("/**\n * ")
	placeholder("Undocumented " + kind.String())

	gap := false

	if len(args) > 0 {
		if cfg.Gap {
			b.WriteString("\n *")
		}

		gap = true

		for _, a := range args {
			b.WriteString("\n * @" + escapeSnippet(a) + " ")
			placeholder("")
		}
	}

	var extra []config.DocBlockExtra

	for _, e := range cfg.Extra {
		if len(e.Types) == 0 || slices.Contains(e.Types, kind.String()) {
			extra = append(extra, e)
		}
	}

	if len(extra) > 0 {
		if !gap && cfg.Gap {
			b.WriteString("\n *")
		}

		for _, e := range extra {
			b.WriteString("\n * @" + escapeSnippet(e.Name) + " ")
			placeholder(e.Default)
		}
	}

	b.WriteString("\n */")

	return b.String()
}

// escapeSnippet escapes what a snippet placeholder reads specially.
func escapeSnippet(s string) string {
	return strings.NewReplacer(`\`, `\\`, `$`, `\$`, `}`, `\}`).Replace(s)
}

// docFunctionArguments are the argument names of the function declared at the
// start of after, the text following a doc block. The declaration is parsed on
// its own: the comment being typed is usually not closed yet, and an unclosed
// comment hides the rest of the file from the document's own parse.
func docFunctionArguments(after string) []string {
	if header, ok := docAssignedFunction(after); ok {
		after = header
	}

	end, found := docFunctionEnd(after)

	var content string

	if found {
		decl := strings.TrimRight(after[:end], "{;") + "{}"
		if closed, ok := closedParameters(after); ok {
			decl = closed + "{}"
		}

		content = "component {\n" + decl + "\n}"
	} else if name, ok := docCFTagStart(after); ok && strings.EqualFold(name, "function") {
		content = "<cfcomponent>\n" + after + "\n</cfcomponent>"
	} else {
		return nil
	}

	pr := parser.Parse("file:///docblock.cfc", content)
	if len(pr.Funcs) == 0 {
		return nil
	}

	out := make([]string, 0, len(pr.Funcs[0].Arguments))
	for _ai := range pr.Funcs[0].Arguments {
		a := &pr.Funcs[0].Arguments[_ai]
		out = append(out, a.Name)
	}

	return out
}

// docAssignedFunction reads a function given to a name
// at the start of s, as the header of a declaration:
// `variables.save = function( x ) {` is `function save( x ) {`.
func docAssignedFunction(s string) (header string, ok bool) {
	if _, declared := docFunctionEnd(s); declared {
		return "", false
	}

	sc := parser.NewSourceScanner(s)
	name := ""

	for prev := (parser.Token{}); ; {
		t := sc.NextSkipComments()

		switch {
		case t.Kind == parser.TokIdent && prev.Kind == parser.TokEquals && strings.EqualFold(t.Value, "function"):
			from := t.Offset + len(t.Value)

			open := sc.NextSkipComments()
			if name == "" || open.Kind != parser.TokLParen {
				return "", false
			}

			params, closed := closedParameters(s[from:])

			return "function " + name + params + " {", closed
		case t.Kind == parser.TokIdent && prev.Kind != parser.TokEquals:
			name = t.Value
		case t.Kind == parser.TokDot && prev.Kind == parser.TokIdent, t.Kind == parser.TokEquals && prev.Kind == parser.TokIdent:
		default:
			return "", false
		}

		prev = t
	}
}

// closedParameters is the header that begins s, up to the `)` that closes its
// parameters, whatever a default holds: `x = '{"a":1}'`, `x = "^.{8,}$"`. There
// is none while they are being written.
func closedParameters(s string) (header string, ok bool) {
	open := strings.IndexByte(s, '(')
	if open < 0 {
		return "", false
	}

	sc := parser.NewSourceScanner(s[open:])

	for depth := 0; ; {
		t := sc.NextSkipComments()
		if t.Kind == parser.TokEOF {
			return "", false
		}

		if t.Kind == parser.TokLParen {
			depth++
		}

		if t.Kind == parser.TokRParen {
			depth--
		}

		if depth == 0 {
			return s[:open+t.Offset+1], true
		}
	}
}

// docTagItems offers the tags and sub-keys of a doc block the cursor is in.
func (s *Server) docTagItems(content string, params *protocol.CompletionParams, before string) ([]protocol.CompletionItem, bool) {
	m := docTagWord(before)
	if m == nil {
		return nil, false
	}

	line := int(params.Position.Line)
	offset := lineStartOffset(content, line) + len(before)

	open := strings.LastIndex(content[:offset], "/**")
	if open < 0 || strings.Contains(content[open:offset], "*/") {
		return nil, false
	}

	end := strings.Index(content[offset:], "*/")
	if end < 0 {
		return nil, true
	}

	following := content[offset+end+2:]

	kind := docTarget(following)
	if kind == docUnknown {
		return nil, true
	}

	subKey := m[4] >= 0 // `@arg.` rather than `@`

	var items []protocol.CompletionItem

	attrs := func(tag string) {
		params := docs.TagParams(tag)
		for i := range params {
			if params[i].Name != "name" {
				items = append(items, protocol.CompletionItem{Label: params[i].Name, Kind: protocol.CompletionItemKindProperty, Documentation: tooltip(params[i].Description)})
			}
		}
	}

	if subKey {
		if kind != docFunction {
			return nil, true
		}

		arg := before[m[2]:m[3]]

		if !lex.ContainsFold(docFunctionArguments(following), arg) {
			return nil, true
		}

		attrs("cfargument")

		return items, true
	}

	switch kind {
	case docFunction:
		attrs("cffunction")

		for _, a := range docFunctionArguments(following) {
			items = append(items, protocol.CompletionItem{Label: a, Kind: protocol.CompletionItemKindProperty})
		}
	case docProperty:
		attrs("cfproperty")
	case docInterface:
		attrs("cfinterface")
	case docComponent:
		attrs("cfcomponent")
	case docUnknown:
	}

	return items, true
}

// lineStartOffset is the byte offset of the start of line in content.
func lineStartOffset(content string, line int) int {
	off := 0

	for range line {
		i := strings.IndexByte(content[off:], '\n')
		if i < 0 {
			return len(content)
		}

		off += i + 1
	}

	return off
}

// cursorOffset is the byte offset of the byte column col of line, or the end
// of content for one past it: byteCol keeps a character beyond its line, and
// an editor can ask about text its last change has not brought here yet.
func cursorOffset(content string, line, col int) int {
	return min(lineStartOffset(content, line)+col, len(content))
}
