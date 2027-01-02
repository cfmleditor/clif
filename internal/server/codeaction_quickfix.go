package server

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// lineSliceWithPrev returns 0-based line target (and line target-1 when
// target > 0) from content in a single scan without splitting the whole
// document, along with whether target is the final line.
func lineSliceWithPrev(content string, target int) (line, prev string, isLast, ok bool) {
	if target < 0 {
		return "", "", false, false
	}

	prevStart := -1
	start := 0

	for range target {
		nl := strings.IndexByte(content[start:], '\n')
		if nl < 0 {
			return "", "", false, false
		}

		prevStart = start
		start += nl + 1
	}

	if prevStart >= 0 {
		prev = content[prevStart : start-1]
	}

	if nl := strings.IndexByte(content[start:], '\n'); nl >= 0 {
		return content[start : start+nl], prev, false, true
	}

	return content[start:], prev, true, true
}

// lineLookup caches the most recently resolved line in content so multiple
// diagnostics on the same line avoid rescanning from byte 0.
type lineLookup struct {
	content string
	lineIdx int
	line    string
	prev    string
	isLast  bool
	ok      bool
	valid   bool
}

func (c *lineLookup) get(target int) (line, prev string, isLast, ok bool) {
	if c.valid && c.lineIdx == target {
		return c.line, c.prev, c.isLast, c.ok
	}

	line, prev, isLast, ok = lineSliceWithPrev(c.content, target)
	c.lineIdx = target
	c.line = line
	c.prev = prev
	c.isLast = isLast
	c.ok = ok
	c.valid = true

	return line, prev, isLast, ok
}

// quickFixActions produces concrete CodeActionKindQuickFix edits for diagnostics
// reported on the current range (structureDiagnostics, CFLint MISSING_VAR, and
// context-aware lint suppression comments).
func (s *Server) quickFixActions(docURI uri.URI, content string, diags []protocol.Diagnostic) []protocol.CodeAction {
	if len(diags) == 0 {
		return nil
	}

	var (
		out   []protocol.CodeAction
		lines = lineLookup{content: content}
		place = suppressPlacer{path: fileuri.Path(docURI), content: content}
	)

	for i := range diags {
		d := &diags[i]
		code := diagCodeString(d.Code)

		switch code {
		case "duplicate-argument":
			if act, ok := s.fixDuplicateArgument(docURI, &lines, d); ok {
				out = append(out, act)
			}

		case "duplicate-attribute":
			if act, ok := s.fixDuplicateAttribute(docURI, content, d); ok {
				out = append(out, act)
			}

		case "MISSING_VAR":
			out = append(out, s.fixMissingVar(docURI, &lines, d)...)

		case routeDiagCode:
			if act, ok := s.fixUnresolvedRoute(d); ok {
				out = append(out, act)
			}
		}

		if isSuppressibleLintDiag(d, code) {
			if act, ok := s.fixSuppressLint(docURI, &lines, d, code, &place); ok {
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

func (s *Server) fixDuplicateArgument(docURI uri.URI, lines *lineLookup, d *protocol.Diagnostic) (protocol.CodeAction, bool) {
	lineText, _, isLast, ok := lines.get(int(d.Range.Start.Line))
	if !ok {
		return protocol.CodeAction{}, false
	}

	tag, ok := argumentTagAt(lineText, byteCol(lineText, 0, d.Range.Start.Character))
	if !ok {
		return protocol.CodeAction{}, false
	}

	line := d.Range.Start.Line
	delRange := protocol.Range{Start: protocol.Position{Line: line}, End: protocol.Position{Line: line + 1}}

	// The tag alone when the line holds anything else, another argument among
	// them; the line with it when not.
	if strings.TrimSpace(lineText) != tag.Text() {
		delRange.Start.Character = lineCol(lineText, tag.Start)
		delRange.End = protocol.Position{Line: line, Character: lineCol(lineText, tag.End)}
	} else if isLast {
		delRange.End = protocol.Position{Line: line, Character: conv.Uint32(lex.UTF16Len(lineText))}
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

// argumentTagAt is the <cfargument> on line that holds the byte column at, when
// the whole of it is there: not one that goes on to the next line, nor one with
// a closing tag that would be left behind.
func argumentTagAt(line string, at int) (parser.CFTag, bool) {
	tags := parser.CFTags(line, "cfargument")
	for i, tag := range tags {
		if tag.Close || at < tag.Start || at >= tag.End {
			continue
		}

		if !strings.HasSuffix(tag.Text(), ">") || (i+1 < len(tags) && tags[i+1].Close) {
			break
		}

		return tag, true
	}

	return parser.CFTag{}, false
}

// fixDuplicateAttribute removes an attribute a tag gives again, the diagnostic
// being on its name, with the value written after it.
func (s *Server) fixDuplicateAttribute(docURI uri.URI, content string, d *protocol.Diagnostic) (protocol.CodeAction, bool) {
	lines := parser.NewLineTable(content)

	line := int(d.Range.Start.Line)

	lineStart, ok := lines.Start(line)
	if !ok {
		return protocol.CodeAction{}, false
	}

	text, _ := lines.Line(content, line)
	name := lineStart + byteCol(text, 0, d.Range.Start.Character)

	tags := parser.CFTags(content)

	i := slices.IndexFunc(tags, func(t parser.CFTag) bool { return t.Start <= name && name < t.End })
	if i < 0 {
		return protocol.CodeAction{}, false
	}

	start, end, ok := tags[i].DuplicateAttrAt(name)
	if !ok {
		return protocol.CodeAction{}, false
	}

	at := rangePositioner(content, lines)
	delRange := protocol.Range{Start: at(start), End: at(end)}

	preferred := true

	return protocol.CodeAction{
		Title:       "Remove duplicate attribute",
		Kind:        &quickFixKind,
		Diagnostics: []protocol.Diagnostic{*d},
		IsPreferred: &preferred,
		Edit:        s.documentEdit(docURI, []protocol.TextEdit{{Range: delRange, NewText: ""}}),
	}, true
}

func (s *Server) fixMissingVar(docURI uri.URI, lines *lineLookup, d *protocol.Diagnostic) []protocol.CodeAction {
	lineText, _, _, ok := lines.get(int(d.Range.Start.Line))
	if !ok {
		return nil
	}

	insertByte, ok := missingVarInsertOffset(lineText)

	if !ok || !namesVariable(d, lineText[insertByte:]) {
		return nil
	}

	col := conv.Uint32(lex.UTF16Len(lineText[:insertByte]))
	pos := protocol.Position{Line: d.Range.Start.Line, Character: col}
	insert := func(title, text string) protocol.CodeAction {
		return protocol.CodeAction{
			Title:       title,
			Kind:        &quickFixKind,
			Diagnostics: []protocol.Diagnostic{*d},
			Edit:        s.documentEdit(docURI, []protocol.TextEdit{{Range: protocol.Range{Start: pos, End: pos}, NewText: text}}),
		}
	}

	out := []protocol.CodeAction{
		insert("Add `var` declaration", "var "),
		insert("Prefix with `local.`", "local."),
		insert("Prefix with `variables.`", "variables."),
	}

	// What a framework's configure() assigns, `coldbox = { … }`, is what the
	// framework reads from the component's variables scope afterwards: made a
	// local, the settings are gone without a word. So is what beforeAll() sets
	// for the specs, or a controller for its view: a variable the function
	// itself never reads is there for something else to read.
	if pr := s.parseResultOf(docURI); pr != nil && (strings.EqualFold(pr.FuncScopeAt(int(d.Range.Start.Line)).Name, "configure") ||
		s.readOutside(docURI, pr, int(d.Range.Start.Line), insertByte)) {
		out = []protocol.CodeAction{out[2], out[0], out[1]}
	}

	preferred := true
	out[0].IsPreferred = &preferred

	return out
}

// readOutside reports whether the variable assigned at byte col of line is for
// code outside the function or callback around it: never read in the function,
// where a loop's variable is not such a one, read or not; or read elsewhere by
// code that does not set it.
func (s *Server) readOutside(docURI uri.URI, pr *parser.ParseResult, line, col int) bool {
	lines := pr.LineTable()

	lineStart, ok := lines.Start(line)
	if !ok {
		return false
	}

	at := lineStart + col
	spans := pr.FunctionSpans()

	fn := enclosingFuncSpan(spans, at)
	if fn == nil || at >= len(pr.Content) {
		return false
	}

	end := at
	for end < len(pr.Content) && isSemIdentByte(pr.Content[end]) {
		end++
	}

	name := pr.Content[at:end]
	uses := parser.FindVariableOccurrences(pr.Content, name, parser.ScopeLocal, fn, spans, nil, true)

	if len(uses) > 0 && !slices.ContainsFunc(uses, func(u parser.VarOccurrence) bool {
		return !parser.AssignedAt(pr.Content, u.End)
	}) {
		return true
	}

	shadows := functionsShadowingVar(s.documentVars(docURI, pr.Content), pr.Content, spans, lines, name)

	return parser.ReadElsewhere(pr.Content, parser.VarOccurrence{Start: at, End: end}, fn, spans, shadows)
}

// namesVariable reports whether text begins with the variable d is about, going
// by its message ("Variable x is not declared …"). The first name on the line
// may be another: `a = 1; b = 2;`, or `name = "q"` in a call that writes q.
func namesVariable(d *protocol.Diagnostic, text string) bool {
	rest, ok := strings.CutPrefix(diagCodeString(d.Message), "Variable ")
	if !ok {
		return true
	}

	name, _, _ := strings.Cut(rest, " ")

	return lex.HasPrefixFold(text, name) && (len(text) == len(name) || !isSemIdentByte(text[len(name)]))
}

// missingVarInsertOffset finds the byte offset of the assigned variable name
// in either a CFScript assignment (`foo = ...`) or a `<cfset foo = ...>` tag,
// returning false if the variable is already `var`-declared or scoped.
func missingVarInsertOffset(lineText string) (int, bool) {
	i := skipBlanks(lineText, 0)
	if i >= len(lineText) {
		return 0, false
	}

	// Tag form: `<cfset foo = ...>`.
	if lex.HasPrefixFold(lineText[i:], "<cfset") && i+6 < len(lineText) && isTagWhitespace(lineText[i+6]) {
		i = skipBlanks(lineText, i+6)
	}

	// A loop's own variable: `for ( key in items )`, `for ( i = 1; … )`.
	loop := false

	if lex.HasPrefixFold(lineText[i:], "for") {
		if open := skipBlanks(lineText, i+len("for")); open < len(lineText) && lineText[open] == '(' {
			i, loop = skipBlanks(lineText, open+1), true
		}
	}

	if i >= len(lineText) || !lex.IsWordStart(lineText[i]) && lineText[i] != '$' {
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
	j := skipBlanks(lineText, i)

	if loop && j > i && lex.HasPrefixFold(lineText[j:], "in") && j+2 < len(lineText) && !isSemIdentByte(lineText[j+2]) {
		return identStart, true
	}

	if j >= len(lineText) || lineText[j] != '=' || (j+1 < len(lineText) && lineText[j+1] == '=') {
		return 0, false
	}

	return identStart, true
}

// skipBlanks is the index of the first byte of s at or after i that is neither
// a space nor a tab.
func skipBlanks(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}

	return i
}

func isSuppressibleLintDiag(d *protocol.Diagnostic, code string) bool {
	// A file with a comment in it is no longer empty, and the comment is then unused.
	if code == "" || code == "AVOID_EMPTY_FILES" || code == "PARSE_ERROR" || code == "UNUSED_SUPPRESSION" || code == "MISPLACED_SUPPRESSION" {
		return false
	}

	rawSrc, ok := d.Source.Get()
	if !ok {
		return false
	}

	if !strings.EqualFold(rawSrc, "lint") && !strings.EqualFold(rawSrc, "cflint") {
		return false
	}

	for i := range len(code) {
		if !lex.IsWord(code[i]) {
			return false
		}
	}

	return true
}

// fixSuppressLint produces a context-aware ignore comment edit, where
// suppressPlacer says a comment can stand:
//   - at the end of a line of script: ` // cflint ignore:<CODE>` (or `,<CODE>`
//     added to one already there);
//   - above a line, matching its indentation: `// @CFLintIgnore <CODE>` in
//     script and `<!--- @CFLintIgnore <CODE> --->` in markup or a `<cfquery>`
//     (or `,<CODE>` added to one already there).
func (s *Server) fixSuppressLint(docURI uri.URI, lines *lineLookup, d *protocol.Diagnostic, code string, place *suppressPlacer) (protocol.CodeAction, bool) {
	lineIdx, how := place.at(int(d.Range.Start.Line))
	if how == suppressNowhere {
		return protocol.CodeAction{}, false
	}

	rawLine, rawPrev, isLast, ok := lines.get(lineIdx)
	if !ok {
		return protocol.CodeAction{}, false
	}

	line := conv.Uint32(lineIdx)
	lineText := strings.TrimSuffix(rawLine, "\r")

	insert := func(line uint32, text string, at int, added string) protocol.TextEdit {
		pos := protocol.Position{Line: line, Character: conv.Uint32(lex.UTF16Len(text[:at]))}

		return protocol.TextEdit{Range: protocol.Range{Start: pos, End: pos}, NewText: added}
	}

	var edit protocol.TextEdit

	if how == suppressAtLineEnd {
		if end, ok := existingLineIgnoreEnd(lineText); ok {
			edit = insert(line, lineText, end, ","+code)
		} else {
			edit = insert(line, lineText, len(lineText), " // cflint ignore:"+code)
		}
	} else {
		script := how == suppressAboveScript
		prevLine := strings.TrimSuffix(rawPrev, "\r")

		if end, ok := existingTagIgnoreEnd(prevLine, script); ok && lineIdx > 0 {
			edit = insert(line-1, prevLine, end, ","+code)
		} else {
			// The last line has no ending of its own to go by.
			crlf := strings.HasSuffix(rawLine, "\r") || isLast && strings.HasSuffix(rawPrev, "\r")
			edit = insertIgnoreAbove(line, lineText, code, script, crlf)
		}
	}

	return protocol.CodeAction{
		Title:       "Suppress " + code + " with ignore comment",
		Kind:        &quickFixKind,
		Diagnostics: []protocol.Diagnostic{*d},
		Edit:        s.documentEdit(docURI, []protocol.TextEdit{edit}),
	}, true
}

func insertIgnoreAbove(line uint32, lineText, code string, script, crlf bool) protocol.TextEdit {
	indentLen := 0
	for indentLen < len(lineText) && (lineText[indentLen] == ' ' || lineText[indentLen] == '\t') {
		indentLen++
	}

	pos := protocol.Position{Line: line, Character: 0}

	comment := "<!--- @CFLintIgnore " + code + " --->\n"
	if script {
		comment = "// @CFLintIgnore " + code + "\n"
	}

	if crlf {
		comment = strings.TrimSuffix(comment, "\n") + "\r\n"
	}

	return protocol.TextEdit{Range: protocol.Range{Start: pos, End: pos}, NewText: lineText[:indentLen] + comment}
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

// existingTagIgnoreEnd is where the rules of the @CFLintIgnore on line end, for
// one in a comment of the kind that stands above script or markup.
func existingTagIgnoreEnd(line string, script bool) (int, bool) {
	const tag = "@CFLintIgnore"

	at := strings.Index(line, tag)
	if at < 0 {
		return 0, false
	}

	if script {
		// A comment line of its own: one after code ends that code's line.
		if !strings.HasPrefix(strings.TrimLeft(line, " \t"), "//") {
			return 0, false
		}
	} else if open := strings.LastIndex(line[:at], "<!---"); open < 0 || strings.Contains(line[open:at], "--->") {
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
