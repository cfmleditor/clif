package server

import (
	"context"
	"encoding/json/v2"
	"strings"

	"github.com/cfmleditor/clif/internal/cache"
	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
)

// handleInlineValue answers textDocument/inlineValue (LSP 3.17).
//
// When a DAP debugger (such as `clif debug --dap`) stops at a line, the editor
// sends the visible viewport range plus Context.StoppedLocation. We return
// variable lookups and evaluatable scoped expressions within the enclosing
// function (or top-level template) up to StoppedLocation.End so the editor can
// display live values inline without running arbitrary function calls.
func (s *Server) handleInlineValue(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.InlineValueParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI

	if _, open := s.getDocument(docURI); !open {
		return nil, nil
	}

	defer s.lockDoc(docURI)()

	content, ok := s.getDocument(docURI)
	if !ok {
		return nil, nil
	}

	s.mu.RLock()
	funcs := s.funcRanges[docURI]
	s.mu.RUnlock()

	values := computeInlineValues(content, funcs, params.Range, params.Context)
	if values == nil {
		return []protocol.InlineValue{}, nil
	}

	return values, nil
}

func computeInlineValues(
	content string,
	funcs []cache.FuncRange,
	viewRange protocol.Range,
	ctx protocol.InlineValueContext,
) []protocol.InlineValue {
	startLine := int(viewRange.Start.Line)
	endLine := int(viewRange.End.Line)

	// Cap at StoppedLocation.End when provided: lines below the stopped frame
	// have not executed yet.
	hasStopped := ctx.StoppedLocation.End.Line > 0 ||
		ctx.StoppedLocation.End.Character > 0 ||
		ctx.StoppedLocation.Start.Line > 0 ||
		ctx.StoppedLocation.Start.Character > 0

	stopLine := endLine
	if hasStopped {
		stopLine = int(ctx.StoppedLocation.End.Line)
		if stopLine < endLine {
			endLine = stopLine
		}
	}

	// Restrict to the enclosing function containing the stopped line so values
	// from earlier unrelated methods in the same CFC are not shown.
	if fn, ok := enclosingFuncRange(funcs, stopLine); ok {
		if fn.Start > startLine {
			startLine = fn.Start
		}

		if fn.End >= 0 && fn.End < endLine {
			endLine = fn.End
		}
	}

	if endLine < startLine {
		return nil
	}

	lines := strings.Split(content, "\n")

	if startLine < 0 {
		startLine = 0
	}

	if endLine >= len(lines) {
		endLine = len(lines) - 1
	}

	if startLine > endLine {
		return nil
	}

	regions := parser.ClassifyRegions(content)

	var out []protocol.InlineValue

	seenPerLine := make(map[int]map[string]bool)

	emit := func(lineIdx, colStart, colEnd int, expr string) {
		if lineIdx < startLine || lineIdx > endLine {
			return
		}

		if hasStopped && lineIdx == int(ctx.StoppedLocation.End.Line) &&
			ctx.StoppedLocation.End.Character > 0 &&
			conv.Uint32(lex.UTF16Len(lines[lineIdx][:colStart])) >= ctx.StoppedLocation.End.Character {
			return
		}

		lower := strings.ToLower(expr)
		if inlineValueSkipName(lower) {
			return
		}

		lineSeen := seenPerLine[lineIdx]
		if lineSeen == nil {
			lineSeen = make(map[string]bool)
			seenPerLine[lineIdx] = lineSeen
		}

		if lineSeen[lower] {
			return
		}

		lineSeen[lower] = true

		r := protocol.Range{
			Start: protocol.Position{
				Line:      conv.Uint32(lineIdx),
				Character: conv.Uint32(lex.UTF16Len(lines[lineIdx][:colStart])),
			},
			End: protocol.Position{
				Line:      conv.Uint32(lineIdx),
				Character: conv.Uint32(lex.UTF16Len(lines[lineIdx][:colEnd])),
			},
		}

		val := expr
		if strings.ContainsRune(expr, '.') {
			out = append(out, &protocol.InlineValueEvaluatableExpression{
				Range:      r,
				Expression: &val,
			})
		} else {
			out = append(out, &protocol.InlineValueVariableLookup{
				Range:               r,
				VariableName:        &val,
				CaseSensitiveLookup: false,
			})
		}
	}

	for _, reg := range regions {
		regLines := strings.Split(reg.Text, "\n")

		regEnd := reg.StartLine + len(regLines) - 1
		if regEnd < startLine || reg.StartLine > endLine {
			continue
		}

		if reg.Kind == parser.RegionScript {
			scanScriptInlineValues(reg.Text, reg.StartLine, lines, startLine, endLine, emit)
		} else {
			scanTagInlineValues(reg.Text, reg.StartLine, lines, startLine, endLine, emit)
		}
	}

	return out
}

func enclosingFuncRange(funcs []cache.FuncRange, line int) (cache.FuncRange, bool) {
	var best cache.FuncRange

	found := false

	for _, fn := range funcs {
		if line >= fn.Start && (fn.End < 0 || line <= fn.End) {
			if !found || (fn.Start >= best.Start && (best.End < 0 || fn.End <= best.End)) {
				best = fn
				found = true
			}
		}
	}

	return best, found
}

type inlineEmitFn func(lineIdx, colStart, colEnd int, expr string)

// scanScriptInlineValues walks a script region tracking comments and strings,
// emitting variable lookups and dotted expressions inside [startLine, endLine].
func scanScriptInlineValues(text string, baseLine int, fullLines []string, startLine, endLine int, emit inlineEmitFn) {
	n := len(text)
	line := baseLine
	lineStart := 0
	inBlockComment := false

	for i := 0; i < n; {
		if line > endLine {
			return
		}

		c := text[i]
		if c == '\n' {
			line++
			i++
			lineStart = i

			continue
		}

		if inBlockComment {
			if c == '*' && i+1 < n && text[i+1] == '/' {
				inBlockComment = false
				i += 2

				continue
			}

			i++

			continue
		}

		// Line comment
		if c == '/' && i+1 < n && text[i+1] == '/' {
			for i < n && text[i] != '\n' {
				i++
			}

			continue
		}

		// Block comment
		if c == '/' && i+1 < n && text[i+1] == '*' {
			inBlockComment = true
			i += 2

			continue
		}

		// String literal: scan for #expr# interpolations inside, skip the rest.
		if c == '"' || c == '\'' {
			i, line, lineStart = scanInlineStringLiteral(text, i, line, lineStart, fullLines, startLine, endLine, emit)

			continue
		}

		// Identifier or dotted chain
		if lex.IsWordStart(c) {
			i = scanInlineScriptIdent(text, i, line, lineStart, fullLines, startLine, emit)

			continue
		}

		i++
	}
}

func scanInlineStringLiteral(
	text string,
	i, line, lineStart int,
	fullLines []string,
	startLine, endLine int,
	emit inlineEmitFn,
) (nextIdx, nextLine, nextLineStart int) {
	n := len(text)
	quote := text[i]
	i++

	for i < n {
		ch := text[i]
		if ch == '\n' {
			line++
			i++
			lineStart = i

			continue
		}

		if ch == quote {
			if i+1 < n && text[i+1] == quote {
				i += 2

				continue
			}

			return i + 1, line, lineStart
		}

		if ch == '#' {
			if i+1 < n && text[i+1] == '#' {
				i += 2

				continue
			}

			hashStart := i + 1

			j := hashStart
			for j < n && text[j] != '#' && text[j] != '\n' && text[j] != quote {
				j++
			}

			if j < n && text[j] == '#' {
				if line >= startLine && line <= endLine {
					colBase := regionColOffset(fullLines, line, text, lineStart)
					scanExprSlice(text[hashStart:j], line, colBase+(hashStart-lineStart), emit)
				}

				i = j + 1

				continue
			}
		}

		i++
	}

	return i, line, lineStart
}

func scanInlineScriptIdent(
	text string,
	i, line, lineStart int,
	fullLines []string,
	startLine int,
	emit inlineEmitFn,
) int {
	n := len(text)

	tokStart := i
	for i < n && lex.IsIdent(text[i]) {
		i++
	}

	// Collect dotted chain segments (e.g., local.user, user.name).
	for i+1 < n && text[i] == '.' && lex.IsWordStart(text[i+1]) {
		i++
		for i < n && lex.IsIdent(text[i]) {
			i++
		}
	}

	tokEnd := i

	if line < startLine {
		return tokEnd
	}

	// Skip function/method calls: `foo(` or `obj.bar(`.
	next := skipInlineSpaces(text, tokEnd)
	if next < n && text[next] == '(' {
		return tokEnd
	}

	// Skip struct literal keys (`key: value`) when not a ternary `? a : b`.
	if next < n && text[next] == ':' && !isPrecededByQuestion(text, lineStart, tokStart) {
		return tokEnd
	}

	// Skip component/function/param declarations (`function foo`, `new Foo`).
	if isDeclOrNewKeywordBefore(text, lineStart, tokStart) {
		return tokEnd
	}

	colBase := regionColOffset(fullLines, line, text, lineStart)
	emit(line, colBase+(tokStart-lineStart), colBase+(tokEnd-lineStart), text[tokStart:tokEnd])

	return tokEnd
}

// scanTagInlineValues scans a tag region for:
//  1. #expr# interpolations (outside <!--- ---> CFML comments)
//  2. Expression bodies inside <cfset ...>, <cfif ...>, <cfelseif ...>, <cfreturn ...>
func scanTagInlineValues(text string, baseLine int, fullLines []string, startLine, endLine int, emit inlineEmitFn) {
	n := len(text)
	line := baseLine
	lineStart := 0
	commentDepth := 0

	for i := 0; i < n; {
		if line > endLine {
			return
		}

		if text[i] == '\n' {
			line++
			i++
			lineStart = i

			continue
		}

		// CFML tag comment <!--- ... ---> (nestable)
		if strings.HasPrefix(text[i:], "<!---") {
			commentDepth++
			i += 5

			continue
		}

		if commentDepth > 0 {
			if strings.HasPrefix(text[i:], "--->") {
				commentDepth--
				i += 4

				continue
			}

			i++

			continue
		}

		// #expr# interpolation anywhere in tag content
		if text[i] == '#' {
			if i+1 < n && text[i+1] == '#' {
				i += 2

				continue
			}

			hashStart := i + 1

			j := hashStart
			for j < n && text[j] != '#' && text[j] != '\n' {
				j++
			}

			if j < n && text[j] == '#' {
				if line >= startLine && line <= endLine {
					colBase := regionColOffset(fullLines, line, text, lineStart)
					scanExprSlice(text[hashStart:j], line, colBase+(hashStart-lineStart), emit)
				}

				i = j + 1

				continue
			}

			i++

			continue
		}

		// Expression CF tags: <cfset ...>, <cfif ...>, <cfelseif ...>, <cfreturn ...>
		if text[i] == '<' && i+3 < n && lex.HasPrefixFold(text[i+1:], "cf") {
			if nextIdx, ok := scanInlineExprTag(text, i, line, lineStart, fullLines, startLine, endLine, emit); ok {
				i = nextIdx

				continue
			}
		}

		i++
	}
}

func scanInlineExprTag(
	text string,
	i, line, lineStart int,
	fullLines []string,
	startLine, endLine int,
	emit inlineEmitFn,
) (int, bool) {
	n := len(text)
	tagNameStart := i + 1

	tagNameEnd := tagNameStart
	for tagNameEnd < n && lex.IsWord(text[tagNameEnd]) {
		tagNameEnd++
	}

	tagLower := strings.ToLower(text[tagNameStart:tagNameEnd])
	if tagLower != "cfset" && tagLower != "cfif" && tagLower != "cfelseif" && tagLower != "cfreturn" {
		return 0, false
	}

	bodyStart := tagNameEnd
	j := bodyStart

	var quote byte

	for j < n && text[j] != '\n' {
		ch := text[j]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}

			j++

			continue
		}

		if ch == '"' || ch == '\'' {
			quote = ch
			j++

			continue
		}

		if ch == '>' {
			break
		}

		j++
	}

	if j >= n || text[j] != '>' {
		return 0, false
	}

	if line >= startLine && line <= endLine {
		colBase := regionColOffset(fullLines, line, text, lineStart)
		scanExprSlice(text[bodyStart:j], line, colBase+(bodyStart-lineStart), emit)
	}

	return j + 1, true
}

// scanExprSlice extracts identifiers and dotted chains from a single-line CFML
// expression slice (e.g. inside #...# or <cfset ...>).
func scanExprSlice(expr string, line, colOffset int, emit inlineEmitFn) {
	n := len(expr)
	for i := 0; i < n; {
		c := expr[i]
		if c == '"' || c == '\'' {
			q := c

			i++
			for i < n {
				if expr[i] == q {
					if i+1 < n && expr[i+1] == q {
						i += 2

						continue
					}

					i++

					break
				}

				i++
			}

			continue
		}

		if lex.IsWordStart(c) {
			tokStart := i
			for i < n && lex.IsIdent(expr[i]) {
				i++
			}

			for i+1 < n && expr[i] == '.' && lex.IsWordStart(expr[i+1]) {
				i++
				for i < n && lex.IsIdent(expr[i]) {
					i++
				}
			}

			tokEnd := i

			next := skipInlineSpaces(expr, tokEnd)
			if next < n && expr[next] == '(' {
				continue
			}

			emit(line, colOffset+tokStart, colOffset+tokEnd, expr[tokStart:tokEnd])

			continue
		}

		i++
	}
}

// regionColOffset computes the byte column offset of a region's line start
// relative to the full document line (handles inline <cfscript> starting mid-line).
func regionColOffset(fullLines []string, line int, regionText string, regionLineStart int) int {
	if line < 0 || line >= len(fullLines) || regionLineStart > 0 {
		return 0
	}

	fullLine := fullLines[line]
	before, _, ok := strings.Cut(regionText, "\n")

	firstLine := regionText
	if ok {
		firstLine = before
	}

	if len(firstLine) < len(fullLine) && strings.HasSuffix(fullLine, firstLine) {
		return len(fullLine) - len(firstLine)
	}

	return 0
}

func skipInlineSpaces(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}

	return i
}

func isPrecededByQuestion(s string, lineStart, tokStart int) bool {
	for j := tokStart - 1; j >= lineStart; j-- {
		if s[j] == '?' {
			return true
		}

		if s[j] == ',' || s[j] == '{' || s[j] == ';' {
			return false
		}
	}

	return false
}

func isDeclOrNewKeywordBefore(s string, lineStart, tokStart int) bool {
	j := tokStart - 1
	for j >= lineStart && (s[j] == ' ' || s[j] == '\t') {
		j--
	}

	if j < lineStart || !lex.IsIdent(s[j]) {
		return false
	}

	end := j + 1
	for j >= lineStart && lex.IsIdent(s[j]) {
		j--
	}

	prev := strings.ToLower(s[j+1 : end])
	switch prev {
	case "function", "component", "interface", "new", "import", "extends", "implements":
		return true
	}

	return false
}

func inlineValueSkipName(lower string) bool {
	if lower == "" {
		return true
	}

	switch lower {
	// Control flow & keywords
	case "if", "else", "for", "while", "do", "switch", "case", "default",
		"break", "continue", "return", "try", "catch", "finally", "throw",
		"rethrow", "var", "local", "variables", "arguments", "this", "super",
		"url", "form", "request", "session", "application", "cgi", "server",
		"client", "cookie", "thread", "cfcatch",
		"true", "false", "null", "yes", "no",
		"and", "or", "not", "xor", "eq", "neq", "gt", "lt", "gte", "lte",
		"is", "mod", "in", "contains", "does", "contain",
		"function", "component", "interface", "property", "import", "new",
		"public", "private", "package", "remote", "required", "static",
		"final", "abstract", "override", "hint", "output", "access", "returntype",
		"any", "void", "string", "numeric", "boolean", "array", "struct",
		"query", "date", "binary", "xml", "uuid", "guid",
		"param", "savecontent", "transaction", "lock", "abort", "exit",
		"include", "cfscript", "extends", "implements", "as", "from", "to", "step":
		return true
	}

	return false
}
