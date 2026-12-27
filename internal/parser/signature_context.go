package parser

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// SignatureCall describes the call and argument at a signature-help cursor.
type SignatureCall struct {
	Name, Qualifier string
	ArgumentName    string
	ArgumentIndex   int
	NameStart       int // where Name starts, a byte offset in the text

	// StartsArgument is whether an argument's name can stand at the cursor:
	// nothing of the argument is written but the name the cursor ends.
	StartsArgument bool
}

// SignatureCallAt scans through the cursor so strings, comments and nested
// literals cannot contribute argument separators. The cursor column is in
// UTF-16. A current parse bounds the scan to the enclosing function.
func (pr *ParseResult) SignatureCallAt(content string, line int, char uint32) SignatureCall {
	var cursor int

	start, limit := 0, len(content)
	if pr != nil && pr.Content == content {
		cursor = pr.offsetAt(line, int(char))
		if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
			start, limit = pr.lineStartsTable().Span(scope.Start, scope.End, len(content))
		}
	} else {
		cursor = PositionToOffset(content, line, int(char))
	}

	if cursor <= start {
		return SignatureCall{}
	}

	if pr != nil && pr.regionsOf == content {
		for i := len(pr.Regions) - 1; i >= 0; i-- {
			region := &pr.Regions[i]
			end := region.Offset + len(region.Text)

			if region.Offset > cursor || end < cursor {
				continue
			}

			lo, hi := max(start, region.Offset), min(max(cursor, limit), end)
			text := region.Text[lo-region.Offset : hi-region.Offset]

			switch region.Kind {
			case RegionScript:
				return scanSignatureCall(text, cursor-lo, NewScriptScanner(text)).from(lo)
			case RegionTag:
				return scanTagSignatureCall(text, cursor-lo).from(lo)
			case RegionSkip:
				// A <script> or <style> block still has its `#...#` evaluated.
				return hashSignatureCall(text, cursor-lo).from(lo)
			}
		}
	}

	text := content[start:max(cursor, limit)]

	return scanSignatureCall(text, cursor-start, NewSourceScanner(text)).from(start)
}

// from is c read from text that starts at offset in the one it is answered for.
func (c SignatureCall) from(offset int) SignatureCall {
	c.NameStart += offset

	return c
}

// Prefer the enclosing CF tag to the surrounding markup. Quotes in HTML
// prose have no bearing on the expression the tag contains.
func scanTagSignatureCall(text string, cursor int) SignatureCall {
	at := strings.LastIndexByte(text[:cursor], '<')
	if at >= 0 && lex.HasPrefixFold(text[at:], "<cf") {
		tag := text[at:]
		if end := tagEndIndex(tag); end < 0 || cursor <= at+end {
			if end >= 0 {
				tag = tag[:end]
			}

			return scanSignatureCall(tag, cursor-at, NewScriptScanner(tag)).from(at)
		}
	}

	if c := hashSignatureCall(text, cursor); c.Name != "" {
		return c
	}

	return scanSignatureCall(text, cursor, NewScanner(text))
}

// hashSignatureCall is the call around cursor in a `#...#` of markup, read from
// the nearest `#` that holds one. Read from the start of the markup, an
// apostrophe in the prose before it would open a string.
func hashSignatureCall(text string, cursor int) SignatureCall {
	const maxHashes = 8 // `#f( "#a#", "#b#", |`

	for hash, n := cursor, 0; n < maxHashes; n++ {
		if hash = strings.LastIndexByte(text[:hash], '#'); hash < 0 {
			break
		}

		expr := text[hash+1:]
		if hash+1 >= cursor || !lex.IsWordStart(expr[0]) && expr[0] != '$' {
			continue
		}

		// An odd number of `#` before the name closed this one: `#a#"; f( |`.
		c := scanSignatureCall(expr, cursor-hash-1, NewScriptScanner(expr))
		if c.Name != "" && strings.Count(expr[:c.NameStart], "#")%2 == 0 {
			return c.from(hash + 1)
		}
	}

	return SignatureCall{}
}

type argumentFrame struct {
	close    TokenKind
	open     int
	argStart int
	argIndex int
	body     bool // a `{` that opens statements, not a struct
}

// opensBody reports whether a `{` after before opens a body: that of a
// function, an arrow function or an `if (…)`. A struct follows neither `)` nor
// `=>`.
func opensBody(before string) bool {
	before = strings.TrimRight(before, " \t\r\n")

	return strings.HasSuffix(before, ")") || strings.HasSuffix(before, "=>")
}

func scanSignatureCall(text string, cursor int, scanner *Scanner) SignatureCall {
	var local [16]argumentFrame

	stack := local[:0]

	for tok := scanner.NextSkipComments(); tok.Kind != TokEOF && tok.Offset < cursor; tok = scanner.NextSkipComments() {
		switch tok.Kind {
		case TokLParen:
			stack = append(stack, argumentFrame{close: TokRParen, open: tok.Offset, argStart: tok.Offset + 1})
		case TokLBrace:
			stack = append(stack, argumentFrame{close: TokRBrace, body: opensBody(text[:tok.Offset])})
		case TokLBracket:
			stack = append(stack, argumentFrame{close: TokRBracket})
		case TokRParen, TokRBrace, TokRBracket:
			if n := len(stack); n > 0 && stack[n-1].close == tok.Kind {
				stack = stack[:n-1]
			}
		case TokString:
			if cursor < tok.Offset+len(tok.Value) {
				for _, span := range interpolatedSpans(tok.Value[1:]) {
					from, to := tok.Offset+1+span.start, tok.Offset+1+span.end
					if from <= cursor && cursor <= to {
						expr := text[from:to]

						return scanSignatureCall(expr, cursor-from, NewScriptScanner(expr)).from(from)
					}
				}

				// A `#` not closed yet.
				if c := hashSignatureCall(text[tok.Offset:cursor], cursor-tok.Offset); c.Name != "" {
					return c.from(tok.Offset)
				}
			}
		case TokComma:
			if n := len(stack); n > 0 && stack[n-1].close == TokRParen {
				stack[n-1].argStart = tok.Offset + 1
				stack[n-1].argIndex++
			}
		default:
		}
	}

	for i, frame := range slices.Backward(stack) {
		// A statement in a callback's body is no argument of the call the
		// callback is given to.
		if frame.body {
			break
		}

		if frame.close != TokRParen {
			continue
		}

		before := strings.TrimRight(text[:frame.open], " \t\r\n")

		name, qualifier := calleeBefore(before, len(before))
		if strings.EqualFold(name, "function") || declaresFunction(before[:len(before)-len(name)]) {
			break // parameters being declared
		}

		if name != "" {
			return SignatureCall{
				Name: name, Qualifier: qualifier,
				ArgumentName:  signatureArgumentName(text[frame.argStart:cursor]),
				ArgumentIndex: frame.argIndex,
				NameStart:     len(before) - len(name),

				StartsArgument: i == len(stack)-1 && argumentStarts(text[frame.argStart:cursor]),
			}
		}
	}

	return SignatureCall{}
}

// declaresFunction reports whether before, the text up to a name, ends with the
// word that declares it a function.
func declaresFunction(before string) bool {
	trimmed := strings.TrimRight(before, " \t\r\n")
	at := len(trimmed) - len("function")

	return len(trimmed) < len(before) && at >= 0 && strings.EqualFold(trimmed[at:], "function") && (at == 0 || !lex.IsIdent(trimmed[at-1]))
}

// argumentStarts reports whether text, an argument up to the cursor, is no more
// than the start of a name.
func argumentStarts(text string) bool {
	tok := NewScriptScanner(text).NextSkipComments()

	return tok.Kind == TokEOF || tok.Kind == TokIdent && tok.Offset+len(tok.Value) == len(text)
}

func signatureArgumentName(text string) string {
	scanner := NewScriptScanner(text)
	name := scanner.NextSkipComments()
	equals := scanner.NextSkipComments()

	if name.Kind != TokIdent || equals.Kind != TokEquals {
		return ""
	}

	// A second equals sign or an arrow belongs to the value expression.
	if following := equals.Offset + 1; following < len(text) && (text[following] == '=' || text[following] == '>') {
		return ""
	}

	return name.Value
}

// InScript reports whether the byte column char of line is in script, a string
// of it included. It is false when content is not the parse's Content.
func (pr *ParseResult) InScript(content string, line, char int) bool {
	return pr.scriptRegionAt(content, line, char) != nil
}

// scriptRegionAt is the script region that holds the byte column char of line,
// or nil: a tag island in one is tags.
func (pr *ParseResult) scriptRegionAt(content string, line, char int) *Region {
	if pr.Content != content {
		return nil
	}

	var script *Region

	regions, cursor := pr.scriptRegions(), pr.offsetAt(line, char)
	for i := range regions {
		r := &regions[i]
		if cursor < r.Offset || cursor > r.Offset+len(r.Text) {
			continue
		}

		if r.Island {
			return nil
		}

		if r.Kind == RegionScript && script == nil {
			script = r
		}
	}

	return script
}

// InScriptCode reports whether the byte column char of line is in script and
// inside no string of it. It is false when content is not the parse's Content.
func (pr *ParseResult) InScriptCode(content string, line, char int) bool {
	region := pr.scriptRegionAt(content, line, char)
	if region == nil {
		return false
	}

	cursor := pr.offsetAt(line, char)
	start := region.Offset

	if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
		from, _ := pr.lineStartsTable().Span(scope.Start, scope.End, len(content))
		start = min(max(start, from), cursor)
	}

	scanner := NewScriptScanner(region.Text[start-region.Offset:])

	for {
		tok := scanner.NextSkipComments()
		if tok.Kind == TokEOF || start+tok.Offset >= cursor {
			return true
		}

		if tok.Kind == TokString && cursor < start+tok.Offset+len(tok.Value) {
			return false
		}
	}
}

// scriptRegions is walkRegions' regions, which an edit inside a function
// keeps, under its lock.
func (pr *ParseResult) scriptRegions() []Region {
	pr.bodies.mu.Lock()
	defer pr.bodies.mu.Unlock()

	regions, _ := pr.walkRegions()

	return regions
}
