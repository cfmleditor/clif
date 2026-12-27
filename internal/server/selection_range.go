package server

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
)

type byteSpan struct {
	start int
	end   int
}

// handleSelectionRange answers textDocument/selectionRange with nested
// selection chains covering words, strings, `#...#` interpolations, balanced
// brackets/blocks, CFML/HTML tags and elements, lines, and the full document.
func (s *Server) handleSelectionRange(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.SelectionRangeParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI
	if _, open := s.getDocument(docURI); !open {
		return nil, nil
	}

	defer s.lockDocOnly(docURI)()

	content, ok := s.getDocument(docURI)
	if !ok {
		return nil, nil
	}

	lines := parser.NewLineTable(content)
	columns := newUTF16Columns(content, lines)
	docSpans := collectSelectionSpans(regionsOf(s.parseResultOf(docURI), content))

	out := make([]protocol.SelectionRange, len(params.Positions))
	for i, pos := range params.Positions {
		off := positionToByteOffset(content, lines, pos)
		out[i] = buildSelectionChain(content, lines, columns, docSpans, off, pos)
	}

	return out, nil
}

func positionToByteOffset(content string, lines parser.LineTable, pos protocol.Position) int {
	if content == "" || len(lines) == 0 {
		return 0
	}

	lineIdx := int(pos.Line)
	if lineIdx < 0 {
		return 0
	}

	if lineIdx >= len(lines) {
		return len(content)
	}

	lineStart := int(lines[lineIdx])
	lineEnd := len(content)

	if lineIdx+1 < len(lines) {
		lineEnd = int(lines[lineIdx+1])
		if lineEnd > lineStart && content[lineEnd-1] == '\n' {
			lineEnd--
		}

		if lineEnd > lineStart && content[lineEnd-1] == '\r' {
			lineEnd--
		}
	}

	col := utf16ColToByte(content[lineStart:lineEnd], int(pos.Character))

	return lineStart + col
}

func utf16ColToByte(line string, utf16Col int) int {
	if utf16Col <= 0 {
		return 0
	}

	units := 0
	for i := 0; i < len(line); {
		if units >= utf16Col {
			return i
		}

		r, size := utf8.DecodeRuneInString(line[i:])
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}

		i += size
	}

	return len(line)
}

func byteSpanToRange(content string, lines parser.LineTable, columns *utf16Columns, sp byteSpan) protocol.Range {
	if len(lines) == 0 {
		return protocol.Range{}
	}

	start := max(0, min(sp.start, len(content)))
	end := max(start, min(sp.end, len(content)))
	sLine := lines.LineOf(start)
	eLine := lines.LineOf(end)

	return protocol.Range{
		Start: protocol.Position{
			Line:      conv.Uint32(sLine),
			Character: conv.Uint32(columns.column(sLine, start)),
		},
		End: protocol.Position{
			Line:      conv.Uint32(eLine),
			Character: conv.Uint32(columns.column(eLine, end)),
		},
	}
}

func buildSelectionChain(content string, lines parser.LineTable, columns *utf16Columns, docSpans []byteSpan, off int, pos protocol.Position) protocol.SelectionRange {
	cands := make([]byteSpan, 0, 12)

	if wStart, wEnd, ok := wordSpanAt(content, off); ok {
		cands = append(cands, byteSpan{start: wStart, end: wEnd})
	}

	for _, sp := range docSpans {
		if sp.start <= off && off <= sp.end && sp.end > sp.start {
			cands = append(cands, sp)
		}
	}

	if lineIdx := lines.LineOf(off); lineIdx >= 0 && lineIdx < len(lines) {
		lStart := int(lines[lineIdx])
		lEnd := len(content)

		if lineIdx+1 < len(lines) {
			lEnd = int(lines[lineIdx+1])
			if lEnd > lStart && content[lEnd-1] == '\n' {
				lEnd--
			}

			if lEnd > lStart && content[lEnd-1] == '\r' {
				lEnd--
			}
		}

		if lEnd > lStart {
			cands = append(cands, byteSpan{start: lStart, end: lEnd})
		}
	}

	if content != "" {
		cands = append(cands, byteSpan{start: 0, end: len(content)})
	}

	if len(cands) == 0 {
		return protocol.SelectionRange{Range: protocol.Range{Start: pos, End: pos}}
	}

	slices.SortFunc(cands, func(a, b byteSpan) int {
		da, db := a.end-a.start, b.end-b.start
		if da != db {
			return da - db
		}

		if a.start != b.start {
			return a.start - b.start
		}

		return a.end - b.end
	})

	// Build a strictly nested sequence from innermost to outermost.
	nested := make([]byteSpan, 0, len(cands))
	for _, sp := range cands {
		if len(nested) == 0 {
			nested = append(nested, sp)

			continue
		}

		prev := nested[len(nested)-1]
		if sp.start <= prev.start && sp.end >= prev.end && (sp.start < prev.start || sp.end > prev.end) {
			nested = append(nested, sp)
		}
	}

	var cur *protocol.SelectionRange
	for _, sp := range slices.Backward(nested) {
		sr := protocol.SelectionRange{
			Range:  byteSpanToRange(content, lines, columns, sp),
			Parent: cur,
		}
		cur = &sr
	}

	return *cur
}

func wordSpanAt(content string, off int) (start, end int, ok bool) {
	if content == "" {
		return 0, 0, false
	}

	i := off
	if i == len(content) || !lex.IsIdent(content[i]) {
		if i > 0 && lex.IsIdent(content[i-1]) {
			i--
		} else {
			return 0, 0, false
		}
	}

	start = i
	for start > 0 && lex.IsIdent(content[start-1]) {
		start--
	}

	end = i + 1
	for end < len(content) && lex.IsIdent(content[end]) {
		end++
	}

	return start, end, end > start
}

func collectSelectionSpans(regions []parser.Region) []byteSpan {
	var spans []byteSpan

	for _, r := range regions {
		switch r.Kind {
		case parser.RegionScript:
			spans = appendScriptSelectionSpans(spans, r.Text, r.Offset)
		case parser.RegionTag:
			spans = appendTagSelectionSpans(spans, r.Text, r.Offset)
		default:
		}
	}

	return spans
}

func appendScriptSelectionSpans(spans []byteSpan, text string, baseOffset int) []byteSpan {
	type openBracket struct {
		kind parser.TokenKind
		off  int
	}

	var stack []openBracket

	var openCount [3]int

	sc := parser.NewSourceScanner(text)

	for {
		t := sc.NextSkipComments()
		if t.Kind == parser.TokEOF {
			break
		}

		switch t.Kind {
		case parser.TokString:
			s := baseOffset + t.Offset
			e := s + len(t.Value)
			spans = append(spans, byteSpan{start: s, end: e})

			if len(t.Value) >= 2 {
				spans = append(spans, byteSpan{start: s + 1, end: e - 1})
			}
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			stack = append(stack, openBracket{kind: t.Kind, off: baseOffset + t.Offset})
			openCount[bracketSlot(t.Kind)]++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			want := matchingOpenKind(t.Kind)
			if openCount[bracketSlot(want)] == 0 {
				continue
			}

			for idx, op := range slices.Backward(stack) {
				openCount[bracketSlot(op.kind)]--
				if op.kind == want {
					openOff := op.off
					closeOff := baseOffset + t.Offset
					spans = append(spans, byteSpan{start: openOff, end: closeOff + 1})

					if closeOff > openOff+1 {
						spans = append(spans, byteSpan{start: openOff + 1, end: closeOff})
					}

					stack = stack[:idx]

					break
				}
			}
		default:
		}
	}

	return spans
}

func matchingOpenKind(closeKind parser.TokenKind) parser.TokenKind {
	switch closeKind {
	case parser.TokRParen:
		return parser.TokLParen
	case parser.TokRBracket:
		return parser.TokLBracket
	case parser.TokRBrace:
		return parser.TokLBrace
	default:
		return parser.TokEOF
	}
}

func appendTagSelectionSpans(spans []byteSpan, text string, baseOffset int) []byteSpan {
	var stack []pageTag

	openCount := make(map[string]int)

	spans = appendInterpolationSpans(spans, text, baseOffset)

	add := func(start, end int) {
		spans = append(spans, byteSpan{start: baseOffset + start, end: baseOffset + end})
	}

	walkPageTags(text, add, func(t *pageTag) bool {
		add(t.start, t.end)

		if !t.closing {
			if !t.selfClosed && !isVoidSelectionTag(t.name) {
				stack = append(stack, *t)
				openCount[t.name]++
			}

			return true
		}

		if openCount[t.name] == 0 {
			return true
		}

		for idx := len(stack) - 1; idx >= 0; idx-- {
			op := &stack[idx]
			openCount[op.name]--

			if op.name == t.name {
				add(op.start, t.end)

				if t.start > op.end {
					add(op.end, t.start)
				}

				stack = stack[:idx]

				break
			}
		}

		return true
	})

	return spans
}

// appendInterpolationSpans adds each `#expr#` of text, with its hashes and
// without them.
func appendInterpolationSpans(spans []byteSpan, text string, baseOffset int) []byteSpan {
	for i := 0; i < len(text); i++ {
		next := strings.IndexByte(text[i:], '#')
		if next < 0 {
			break
		}

		i += next

		end, ok := parser.WholeHashExpr(text, i)
		if !ok {
			continue
		}

		if end > i+1 {
			start, stop := baseOffset+i, baseOffset+end+1
			spans = append(spans, byteSpan{start: start, end: stop}, byteSpan{start: start + 1, end: stop - 1})
		}

		i = end
	}

	return spans
}

func isVoidSelectionTag(name string) bool {
	switch name {
	case "cfset", "cfreturn", "cfparam", "cfargument", "cfproperty", "cfinclude",
		"cfbreak", "cfcontinue", "cfabort", "cfexit", "cfrethrow", "cfthrow",
		"cfqueryparam", "cfhttpparam", "cfprocparam", "cfprocresult", "cflocation",
		"cfheader", "cfcontent", "cfcookie", "cfdump", "cflog", "cfsetting", "cfimport",
		"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
		return true
	default:
		return false
	}
}
