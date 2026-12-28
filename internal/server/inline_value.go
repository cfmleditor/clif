package server

import (
	"context"
	"encoding/json/v2"
	"strings"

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
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	var funcs []parser.FuncScope
	if pr != nil {
		funcs = pr.Scopes
	}

	values := computeInlineValues(content, funcs, params.Range, params.Context)
	if values == nil {
		return []protocol.InlineValue{}, nil
	}

	return values, nil
}

func computeInlineValues(
	content string,
	funcs []parser.FuncScope,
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

	regions, starts := parser.ClassifyRegionsIdx(content)
	if starts == nil {
		starts = parser.NewLineTable(content)
	}

	if startLine < 0 {
		startLine = 0
	}

	if endLine >= starts.Lines() {
		endLine = starts.Lines() - 1
	}

	if startLine > endLine {
		return nil
	}

	columns := newUTF16Columns(content, starts)
	inFunction, _ := enclosingFuncRange(funcs, stopLine)
	seenPerLine := make(map[int]map[string]bool)

	var out []protocol.InlineValue

	emit := func(from, to int) {
		start := columns.position(from)
		lineIdx := int(start.Line)

		if lineIdx < startLine || lineIdx > endLine {
			return
		}

		if hasStopped && start.Line == ctx.StoppedLocation.End.Line &&
			ctx.StoppedLocation.End.Character > 0 &&
			start.Character >= ctx.StoppedLocation.End.Character {
			return
		}

		// Stopped in a page's own code, a function above it has not these
		// variables.
		if hasStopped && inFunction.Name == "" {
			if _, ok := enclosingFuncRange(funcs, lineIdx); ok {
				return
			}
		}

		expr := content[from:to]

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

		r := protocol.Range{Start: start, End: columns.position(to)}

		if strings.ContainsRune(expr, '.') {
			out = append(out, &protocol.InlineValueEvaluatableExpression{
				Range:      r,
				Expression: &expr,
			})
		} else {
			out = append(out, &protocol.InlineValueVariableLookup{
				Range:               r,
				VariableName:        &expr,
				CaseSensitiveLookup: false,
			})
		}
	}

	from, _ := starts.Start(startLine)
	_, to := starts.Span(startLine, endLine, len(content))
	scan := inlineScan{content: content, from: from, to: to, emit: emit}
	outSpans := parser.OutputSpans(content)

	for _, reg := range regions {
		end := reg.Offset + len(reg.Text)
		if end <= from || reg.Offset >= to {
			continue
		}

		if reg.Kind == parser.RegionScript {
			scan.expression(reg.Offset, end)
		} else {
			scan.markup(reg.Offset, end, outSpans)
		}
	}

	return out
}

func enclosingFuncRange(funcs []parser.FuncScope, line int) (parser.FuncScope, bool) {
	var best parser.FuncScope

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

// inlineScan finds the variables that code in content[from:to] reads or sets.
type inlineScan struct {
	content  string
	from, to int
	emit     func(from, to int)
}

// inlineBracket is a bracket the scan is inside of.
type inlineBracket struct {
	// named is a call's arguments or a struct literal, where `name =` and
	// `name:` are names of its own.
	named bool
	// choices are the `?` still waiting for their `:`.
	choices int
}

// expression reads the script at content[lo:hi]: a region, a tag's
// expression, or what stands between two hashes.
func (s *inlineScan) expression(lo, hi int) {
	sc := parser.NewScriptScanner(s.content[lo:hi])
	stack := []inlineBracket{{}}

	// before and prev are the last two tokens passed.
	var before, prev parser.Token

	for tok := sc.NextSkipComments(); tok.Kind != parser.TokEOF; tok = sc.NextSkipComments() {
		if lo+tok.Offset >= s.to {
			return
		}

		top := &stack[len(stack)-1]

		switch tok.Kind {
		case parser.TokString:
			s.hashes(lo+tok.Offset+1, lo+tok.Offset+len(tok.Value))
		case parser.TokLParen, parser.TokLBrace:
			stack = append(stack, inlineBracket{named: opensNames(tok.Kind, before, prev)})
		case parser.TokLBracket:
			stack = append(stack, inlineBracket{})
		case parser.TokRParen, parser.TokRBrace, parser.TokRBracket:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case parser.TokQuestion:
			if next := sc.PeekSkipComments().Kind; next != parser.TokDot && next != parser.TokColon {
				top.choices++
			}
		case parser.TokColon:
			top.choices = max(top.choices-1, 0)
		case parser.TokIdent:
			end := tok.Offset + len(tok.Value)
			last := tok

			for {
				after := *sc
				if after.NextSkipComments().Kind != parser.TokDot {
					break
				}

				member := after.NextSkipComments()
				if member.Kind != parser.TokIdent {
					break
				}

				*sc = after
				end = member.Offset + len(member.Value)
				last = member
			}

			// `u?.name`, or a chain over several lines, is no name to look up.
			plain := !strings.ContainsAny(s.content[lo+tok.Offset:lo+end], "? \t\r\n/<")

			if plain && lo+tok.Offset >= s.from && isInlineVariable(sc, top, prev, tok, last) {
				s.emit(lo+tok.Offset, lo+end)
			}

			before, prev = prev, last

			continue
		default:
		}

		before, prev = prev, tok
	}
}

// opensNames reports whether a bracket opens a call's arguments or a struct
// literal, by the two tokens before it, rather than a condition, a parameter
// list or a block.
func opensNames(kind parser.TokenKind, before, prev parser.Token) bool {
	if kind == parser.TokLBrace {
		switch prev.Kind {
		case parser.TokEquals, parser.TokLParen, parser.TokComma, parser.TokLBracket, parser.TokColon, parser.TokAmpersand, parser.TokQuestion:
			return true
		case parser.TokIdent:
			return strings.EqualFold(prev.Value, "return")
		default:
			return false
		}
	}

	if prev.Kind != parser.TokIdent || before.Kind == parser.TokIdent && strings.EqualFold(before.Value, "function") {
		return false
	}

	switch strings.ToLower(prev.Value) {
	case "if", "for", "while", "switch", "catch", "return", "function", "in", "and", "or", "not", "case":
		return false
	default:
		return true
	}
}

// isInlineVariable reports whether the name or dotted chain from first to last,
// just read, is one a debugger can look up: not a call, a member of what comes
// before it, a type, an attribute, or an argument's or a struct key's name.
func isInlineVariable(sc *parser.Scanner, in *inlineBracket, prev, first, last parser.Token) bool {
	after := *sc
	next := after.NextSkipComments()

	switch prev.Kind {
	case parser.TokDot, parser.TokDoubleColon:
		return false
	case parser.TokNumber:
		if prev.Offset+len(prev.Value) == first.Offset {
			return false
		}
	case parser.TokIdent:
		switch strings.ToLower(prev.Value) {
		case "function", "component", "interface", "new", "import", "extends", "implements":
			return false
		}
	default:
	}

	assigned := next.Kind == parser.TokEquals && after.PeekSkipComments().Kind != parser.TokEquals

	switch {
	case next.Kind == parser.TokLParen, next.Kind == parser.TokDoubleColon:
		return false
	case next.Kind == parser.TokIdent && next.Line == last.Line && !isOperatorWord(next.Value) && !isOperatorWord(last.Value):
		// `User user`: a type.
		return false
	case in.named && (assigned || next.Kind == parser.TokColon && in.choices == 0):
		return false
	case assigned && prev.Line == first.Line:
		// `lock name="a" timeout=5`
		switch prev.Kind {
		case parser.TokString, parser.TokNumber:
			return false
		case parser.TokIdent:
			switch strings.ToLower(prev.Value) {
			case "var", "final", "static", "else", "do", "return":
			default:
				return false
			}
		default:
		}
	}

	return true
}

func isOperatorWord(word string) bool {
	switch strings.ToLower(word) {
	case "in", "is", "eq", "neq", "equal", "gt", "gte", "ge", "lt", "lte", "le", "greater", "less",
		"and", "or", "not", "xor", "eqv", "imp", "mod", "contains", "does":
		return true
	default:
		return false
	}
}

// hashes reads the `#expr#` of a string or an attribute value.
func (s *inlineScan) hashes(lo, hi int) {
	for i := lo; i < hi; {
		rel := strings.IndexByte(s.content[i:hi], '#')
		if rel < 0 {
			return
		}

		i = s.hash(i+rel, hi)
	}
}

// hash reads the expression that opens at the hash content[i], and is where to
// go on from.
func (s *inlineScan) hash(i, hi int) int {
	if i+1 < hi && s.content[i+1] == '#' {
		return i + 2
	}

	end, _ := parser.HashExprEnd(s.content[:hi], i)
	if end < 0 {
		return i + 1
	}

	if end >= s.from {
		s.expression(i+1, end)
	}

	return end + 1
}

// markup reads a region of tags and text: the expression of a <cfset>, <cfif>,
// <cfelseif> or <cfreturn>, and each `#expr#` that is evaluated, in a CF tag or
// where the page puts out text. Elsewhere a hash is a colour, or an id.
func (s *inlineScan) markup(lo, hi int, outSpans [][2]int) {
	for i := lo; i < min(hi, s.to); {
		rel := strings.IndexAny(s.content[i:hi], "<#")
		if rel < 0 {
			return
		}

		i += rel

		switch {
		case s.content[i] == '#':
			if i >= s.from && inOutputSpans(outSpans, i) {
				i = s.hash(i, hi)
			} else {
				i++
			}
		case strings.HasPrefix(s.content[i:hi], "<!---"):
			i = parser.SkipCFMLComment(s.content[:hi], i)
		case lex.HasPrefixFold(s.content[i:hi], "<cf"):
			end := parser.CFTagEnd(s.content[i:hi])
			if end < 0 {
				i++

				continue
			}

			name := i + 1
			for name < i+end && lex.IsWord(s.content[name]) {
				name++
			}

			if i+end >= s.from {
				switch strings.ToLower(s.content[i+1 : name]) {
				case "cfset", "cfif", "cfelseif", "cfreturn":
					s.expression(name, i+end)
				default:
					s.hashes(name, i+end)
				}
			}

			i += end + 1
		default:
			i++
		}
	}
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
