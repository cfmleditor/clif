package server

import (
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// quickFixActions produces concrete CodeActionKindQuickFix edits for diagnostics
// reported on the current range (structureDiagnostics, CFLint MISSING_VAR, and
// context-aware lint suppression comments).
func (s *Server) quickFixActions(docURI uri.URI, content string, diags []protocol.Diagnostic) []protocol.CodeAction {
	if len(diags) == 0 {
		return nil
	}

	var (
		out     []protocol.CodeAction
		lines   []string
		regions []parser.Region
		parsed  bool
	)

	getLines := func() []string {
		if lines == nil {
			lines = strings.Split(content, "\n")
		}

		return lines
	}

	lineInScript := func(lineIdx int) bool {
		if !parsed {
			regions = lint.FileRegions(fileuri.Path(docURI), content)
			parsed = true
		}

		inScript := false

		for _, r := range regions {
			endLine := r.StartLine + strings.Count(r.Text, "\n")
			if lineIdx < r.StartLine || lineIdx > endLine {
				continue
			}

			if r.Kind == parser.RegionTag && r.Island {
				return false
			}

			if r.Kind == parser.RegionScript {
				inScript = true
			}
		}

		return inScript
	}

	for i := range diags {
		d := diags[i]
		code := diagCodeString(d.Code)

		switch code {
		case "duplicate-argument":
			if act, ok := s.fixDuplicateArgument(docURI, getLines(), &d); ok {
				out = append(out, act)
			}

		case "duplicate-attribute":
			if act, ok := s.fixDuplicateAttribute(docURI, getLines(), &d); ok {
				out = append(out, act)
			}

		case "MISSING_VAR":
			out = append(out, s.fixMissingVar(docURI, getLines(), &d)...)

		case routeDiagCode:
			if act, ok := s.fixUnresolvedRoute(&d); ok {
				out = append(out, act)
			}
		}

		if isSuppressibleLintDiag(&d, code) {
			if act, ok := s.fixSuppressLint(docURI, getLines(), &d, code, lineInScript(int(d.Range.Start.Line))); ok {
				out = append(out, act)
			}
		}
	}

	return out
}

var quickFixKind = protocol.CodeActionKindQuickFix

func diagCodeString(code any) string {
	if s, ok := code.(protocol.String); ok {
		return string(s)
	}

	if s, ok := code.(string); ok {
		return s
	}

	return ""
}

func (s *Server) fixDuplicateArgument(docURI uri.URI, lines []string, d *protocol.Diagnostic) (protocol.CodeAction, bool) {
	lineIdx := int(d.Range.Start.Line)
	if lineIdx < 0 || lineIdx >= len(lines) {
		return protocol.CodeAction{}, false
	}

	trimmed := strings.TrimSpace(lines[lineIdx])
	if !strings.HasPrefix(strings.ToLower(trimmed), "<cfargument") || !strings.HasSuffix(trimmed, ">") {
		return protocol.CodeAction{}, false
	}

	delRange := protocol.Range{
		Start: protocol.Position{Line: d.Range.Start.Line, Character: 0},
		End:   protocol.Position{Line: d.Range.Start.Line + 1, Character: 0},
	}
	if lineIdx == len(lines)-1 {
		delRange.End = protocol.Position{
			Line:      d.Range.Start.Line,
			Character: conv.Uint32(lex.UTF16Len(lines[lineIdx])),
		}
	}

	preferred := true

	return protocol.CodeAction{
		Title:       "Remove duplicate <cfargument>",
		Kind:        &quickFixKind,
		Diagnostics: []protocol.Diagnostic{*d},
		IsPreferred: &preferred,
		Edit:        s.documentEdit(docURI, []protocol.TextEdit{{Range: delRange, NewText: ""}}),
	}, true
}

func (s *Server) fixDuplicateAttribute(docURI uri.URI, lines []string, d *protocol.Diagnostic) (protocol.CodeAction, bool) {
	lineIdx := int(d.Range.Start.Line)
	if lineIdx < 0 || lineIdx >= len(lines) || d.Range.Start.Line != d.Range.End.Line {
		return protocol.CodeAction{}, false
	}

	delRange := d.Range
	lineText := lines[lineIdx]
	startByte := byteCol(lineText, 0, delRange.Start.Character)

	if startByte > 0 && startByte <= len(lineText) && lineText[startByte-1] == ' ' {
		delRange.Start.Character--
	}

	preferred := true

	return protocol.CodeAction{
		Title:       "Remove duplicate attribute",
		Kind:        &quickFixKind,
		Diagnostics: []protocol.Diagnostic{*d},
		IsPreferred: &preferred,
		Edit:        s.documentEdit(docURI, []protocol.TextEdit{{Range: delRange, NewText: ""}}),
	}, true
}

func (s *Server) fixMissingVar(docURI uri.URI, lines []string, d *protocol.Diagnostic) []protocol.CodeAction {
	lineIdx := int(d.Range.Start.Line)
	if lineIdx < 0 || lineIdx >= len(lines) {
		return nil
	}

	lineText := lines[lineIdx]
	insertByte, ok := missingVarInsertOffset(lineText)

	if !ok {
		return nil
	}

	col := conv.Uint32(lex.UTF16Len(lineText[:insertByte]))
	pos := protocol.Position{Line: d.Range.Start.Line, Character: col}
	insRange := protocol.Range{Start: pos, End: pos}
	preferred := true

	return []protocol.CodeAction{
		{
			Title:       "Add `var` declaration",
			Kind:        &quickFixKind,
			Diagnostics: []protocol.Diagnostic{*d},
			IsPreferred: &preferred,
			Edit:        s.documentEdit(docURI, []protocol.TextEdit{{Range: insRange, NewText: "var "}}),
		},
		{
			Title:       "Prefix with `local.`",
			Kind:        &quickFixKind,
			Diagnostics: []protocol.Diagnostic{*d},
			Edit:        s.documentEdit(docURI, []protocol.TextEdit{{Range: insRange, NewText: "local."}}),
		},
	}
}

// missingVarInsertOffset finds the byte offset of the assigned variable name
// in either a CFScript assignment (`foo = ...`) or a `<cfset foo = ...>` tag,
// returning false if the variable is already `var`-declared or scoped.
func missingVarInsertOffset(lineText string) (int, bool) {
	i := 0
	for i < len(lineText) && (lineText[i] == ' ' || lineText[i] == '\t') {
		i++
	}

	if i >= len(lineText) {
		return 0, false
	}

	// Tag form: `<cfset foo = ...>`.
	if strings.HasPrefix(strings.ToLower(lineText[i:]), "<cfset") && i+6 < len(lineText) && isTagWhitespace(lineText[i+6]) {
		i += 6
		for i < len(lineText) && (lineText[i] == ' ' || lineText[i] == '\t') {
			i++
		}
	}

	if i >= len(lineText) || !lex.IsWordStart(lineText[i]) {
		return 0, false
	}

	identStart := i
	for i < len(lineText) && isSemIdentByte(lineText[i]) {
		i++
	}

	ident := lineText[identStart:i]
	if strings.EqualFold(ident, "var") {
		return 0, false
	}

	// Skip whitespace after identifier; must be followed by `=` (not `.`, `==`, `(`).
	j := i
	for j < len(lineText) && (lineText[j] == ' ' || lineText[j] == '\t') {
		j++
	}

	if j >= len(lineText) || lineText[j] != '=' || (j+1 < len(lineText) && lineText[j+1] == '=') {
		return 0, false
	}

	return identStart, true
}

func isSuppressibleLintDiag(d *protocol.Diagnostic, code string) bool {
	if code == "" || code == "PARSE_ERROR" || code == "UNUSED_SUPPRESSION" || code == "MISPLACED_SUPPRESSION" {
		return false
	}

	rawSrc, ok := d.Source.Get()
	if !ok {
		return false
	}

	src := strings.ToLower(rawSrc)
	if src != "lint" && src != "cflint" {
		return false
	}

	for i := range len(code) {
		if !lex.IsWord(code[i]) {
			return false
		}
	}

	return true
}

// fixSuppressLint produces a context-aware ignore comment edit:
//   - in CFScript: appends ` // cflint ignore:<CODE>` at the end of the line
//     (or appends `,<CODE>` to an existing `// cflint ignore:` on that line);
//   - in Tag CFML / `<cfquery>`: inserts `<!--- @CFLintIgnore <CODE> --->` on
//     the line directly above, matching the line's indentation (or appends
//     `,<CODE>` to an existing `@CFLintIgnore` on the previous line).
func (s *Server) fixSuppressLint(docURI uri.URI, lines []string, d *protocol.Diagnostic, code string, inScript bool) (protocol.CodeAction, bool) {
	lineIdx := int(d.Range.Start.Line)
	if lineIdx < 0 || lineIdx >= len(lines) {
		return protocol.CodeAction{}, false
	}

	lineText := strings.TrimSuffix(lines[lineIdx], "\r")

	var edit protocol.TextEdit

	switch {
	case inScript:
		if insByte, ok := existingLineIgnoreEnd(lineText); ok {
			col := conv.Uint32(lex.UTF16Len(lineText[:insByte]))
			pos := protocol.Position{Line: d.Range.Start.Line, Character: col}
			edit = protocol.TextEdit{Range: protocol.Range{Start: pos, End: pos}, NewText: "," + code}
		} else {
			col := conv.Uint32(lex.UTF16Len(lineText))
			pos := protocol.Position{Line: d.Range.Start.Line, Character: col}
			edit = protocol.TextEdit{Range: protocol.Range{Start: pos, End: pos}, NewText: " // cflint ignore:" + code}
		}
	case lineIdx > 0:
		prevLine := strings.TrimSuffix(lines[lineIdx-1], "\r")
		if insByte, ok := existingTagIgnoreEnd(prevLine); ok {
			col := conv.Uint32(lex.UTF16Len(prevLine[:insByte]))
			pos := protocol.Position{Line: d.Range.Start.Line - 1, Character: col}
			edit = protocol.TextEdit{Range: protocol.Range{Start: pos, End: pos}, NewText: "," + code}
		} else {
			edit = insertTagIgnoreAbove(d.Range.Start.Line, lineText, code)
		}
	default:
		edit = insertTagIgnoreAbove(d.Range.Start.Line, lineText, code)
	}

	return protocol.CodeAction{
		Title:       "Suppress " + code + " with ignore comment",
		Kind:        &quickFixKind,
		Diagnostics: []protocol.Diagnostic{*d},
		Edit:        s.documentEdit(docURI, []protocol.TextEdit{edit}),
	}, true
}

func insertTagIgnoreAbove(line uint32, lineText, code string) protocol.TextEdit {
	indentLen := 0
	for indentLen < len(lineText) && (lineText[indentLen] == ' ' || lineText[indentLen] == '\t') {
		indentLen++
	}

	pos := protocol.Position{Line: line, Character: 0}

	return protocol.TextEdit{
		Range:   protocol.Range{Start: pos, End: pos},
		NewText: lineText[:indentLen] + "<!--- @CFLintIgnore " + code + " --->\n",
	}
}

func existingLineIgnoreEnd(line string) (int, bool) {
	at := strings.Index(line, "//")
	for at >= 0 {
		j := lex.SkipSpace(line, at+2)
		if strings.HasPrefix(line[j:], "cflint") {
			k := lex.SkipSpace(line, j+len("cflint"))
			if k > j+len("cflint") && strings.HasPrefix(line[k:], "ignore:") {
				end := k + len("ignore:")
				for end < len(line) && (lex.IsWord(line[end]) || line[end] == ',') {
					end++
				}

				if end > k+len("ignore:") {
					return end, true
				}
			}
		}

		next := strings.Index(line[at+2:], "//")
		if next < 0 {
			break
		}

		at += 2 + next
	}

	return 0, false
}

func existingTagIgnoreEnd(line string) (int, bool) {
	const tag = "@CFLintIgnore"

	// Only a mention inside a CFML comment is a suppression.
	at := strings.Index(line, tag)
	if at < 0 || strings.LastIndex(line[:at], "<!---") < 0 || strings.Contains(line[strings.LastIndex(line[:at], "<!---"):at], "--->") {
		return 0, false
	}

	start := lex.SkipSpace(line, at+len(tag))
	if start == at+len(tag) {
		return 0, false
	}

	end := start
	for end < len(line) && (lex.IsWord(line[end]) || line[end] == ',') {
		end++
	}

	if end == start {
		return 0, false
	}

	return end, true
}
