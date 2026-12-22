package resolve

import (
	"slices"
	"sort"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// arrayLiteralElement returns the common component (or sorted pipe-union of
// components) when expression is a non-empty array literal `[ e1, e2, ... ]`
// whose every element resolves to a concrete component. Empty arrays, spreads,
// primitives, or unknown elements yield "".
func (r *Resolver) arrayLiteralElement(expression string, header int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	tokens := producerTokens(expression)
	if len(tokens) < 3 || tokens[0].Kind != parser.TokLBracket || producerGroupEnd(tokens, 0, parser.TokLBracket, parser.TokRBracket) != len(tokens)-1 {
		return ""
	}

	pieces := producerSplit(tokens[1 : len(tokens)-1])
	if len(pieces) == 0 {
		return ""
	}

	var elements []string

	for _, piece := range pieces {
		if len(piece) == 0 || piece[0].Kind == parser.TokDot {
			return ""
		}

		comp := r.argumentExprComponent(piece, conv.Uint32(header), caller, pr, baseDir, lookupCtx{depth: depth + 1})
		if comp == "" || strings.HasPrefix(comp, "$") {
			return ""
		}

		for alt := range strings.SplitSeq(comp, "|") {
			if !slices.ContainsFunc(elements, func(held string) bool { return cfpath.SamePath(held, alt) }) {
				elements = append(elements, alt)
			}
		}
	}

	slices.Sort(elements)

	return strings.Join(elements, "|")
}

// arrayMutatedBetween reports whether content between fromByte and toByte
// performs an in-place mutation on the array variable name (e.g. `name.append`,
// `name[i] =`, or `arrayAppend(name, ...)`), which invalidates an element type
// inferred from the array's initial literal.
func arrayMutatedBetween(content, name string, fromByte, toByte int) bool {
	if fromByte < 0 || toByte <= fromByte || toByte > len(content) || name == "" {
		return false
	}

	tokens := allTokens(content[fromByte:toByte])
	for i, t := range tokens {
		if t.Kind != parser.TokIdent {
			continue
		}

		if strings.EqualFold(t.Value, name) && (i == 0 || tokens[i-1].Kind != parser.TokDot) {
			if isArrayMemberMutation(tokens, i) || isArrayIndexedWrite(tokens, i) {
				return true
			}
		}

		if isArrayMutatingBuiltin(t.Value) && i+2 < len(tokens) && tokens[i+1].Kind == parser.TokLParen && (i == 0 || tokens[i-1].Kind != parser.TokDot) {
			if tokens[i+2].Kind == parser.TokIdent && strings.EqualFold(tokens[i+2].Value, name) {
				return true
			}
		}
	}

	return false
}

func isArrayMemberMutation(tokens []parser.Token, nameIdx int) bool {
	if nameIdx+3 >= len(tokens) || tokens[nameIdx+1].Kind != parser.TokDot || tokens[nameIdx+2].Kind != parser.TokIdent || tokens[nameIdx+3].Kind != parser.TokLParen {
		return false
	}

	switch strings.ToLower(tokens[nameIdx+2].Value) {
	case "append", "prepend", "insertat", "set", "push", "unshift", "splice", "resize", "clear", "swap":
		return true
	default:
		return false
	}
}

func isArrayIndexedWrite(tokens []parser.Token, nameIdx int) bool {
	if nameIdx+1 >= len(tokens) || tokens[nameIdx+1].Kind != parser.TokLBracket {
		return false
	}

	closeIdx := producerGroupEnd(tokens, nameIdx+1, parser.TokLBracket, parser.TokRBracket)
	if closeIdx < 0 || closeIdx+1 >= len(tokens) {
		return false
	}

	return tokens[closeIdx+1].Kind == parser.TokEquals && (closeIdx+2 >= len(tokens) || tokens[closeIdx+2].Kind != parser.TokEquals)
}

func isArrayMutatingBuiltin(name string) bool {
	switch strings.ToLower(name) {
	case "arrayappend", "arrayprepend", "arrayinsertat", "arrayset", "arraypush", "arrayunshift", "arraysplice", "arrayresize", "arrayclear", "arrayswap":
		return true
	default:
		return false
	}
}

// collectionCallChain parses a method-call chain whose receiver may be either a
// standard identifier/dotted chain (via callChain) or a bracketed array literal
// such as `[ 1 ].map( fn )` or `[ new Other() ].filter( f )`.
func collectionCallChain(rhs string) (receiver string, calls []chainCall, ok bool) {
	if receiver, calls, ok = callChain(rhs); ok {
		return receiver, calls, true
	}

	s := strings.TrimSpace(rhs)
	if !strings.HasPrefix(s, "[") {
		return "", nil, false
	}

	end := closingBracket(s, 0)
	if end < 0 {
		return "", nil, false
	}

	receiver = s[:end+1]
	rest := strings.TrimLeft(s[end+1:], " \t\r\n")

	rest = strings.TrimPrefix(rest, "?")
	if !strings.HasPrefix(rest, ".") {
		return "", nil, false
	}

	rest = strings.TrimLeft(rest[1:], " \t\r\n")

	subRecv, calls, ok := callChain(rest)
	if !ok || subRecv != "" || len(calls) == 0 {
		return "", nil, false
	}

	return receiver, calls, true
}

// receiverExprBeforeDot extracts the source text of the receiver expression
// immediately preceding `.method` when the method name starts at methodStart.
// Returns "" for non-expression receivers (such as string literals).
func receiverExprBeforeDot(tokens []parser.Token, content string, methodStart int) string {
	idx := sort.Search(len(tokens), func(i int) bool { return tokens[i].Offset >= methodStart })
	if idx >= len(tokens) || tokens[idx].Offset != methodStart || idx < 2 {
		return ""
	}

	dot := idx - 1
	if tokens[dot].Kind != parser.TokDot {
		return ""
	}

	if dot > 0 && tokens[dot-1].Kind == parser.TokQuestion {
		dot--
	}

	if dot <= 0 {
		return ""
	}

	startTok := walkReceiverBack(tokens, dot-1)
	if startTok < 0 {
		return ""
	}

	from := tokens[startTok].Offset
	to := tokens[dot].Offset

	if from < 0 || to <= from || to > len(content) {
		return ""
	}

	return strings.TrimSpace(content[from:to])
}

func walkReceiverBack(tokens []parser.Token, pos int) int {
	for pos >= 0 {
		switch tokens[pos].Kind {
		case parser.TokRParen:
			open := matchingOpenBackward(tokens, pos, parser.TokLParen, parser.TokRParen)
			if open < 0 {
				return -1
			}

			pos = open
			if pos > 0 && isPostfixContinuation(tokens[pos-1].Kind) {
				pos--

				continue
			}

			return pos
		case parser.TokRBracket:
			open := matchingOpenBackward(tokens, pos, parser.TokLBracket, parser.TokRBracket)
			if open < 0 {
				return -1
			}

			pos = open
			if pos > 0 && isPostfixContinuation(tokens[pos-1].Kind) {
				pos--

				continue
			}

			return pos
		case parser.TokIdent:
			if pos >= 2 && tokens[pos-1].Kind == parser.TokDot {
				pos -= 2
				if pos >= 1 && tokens[pos].Kind == parser.TokQuestion {
					pos--
				}

				continue
			}

			return pos
		default:
			return -1
		}
	}

	return -1
}

func isPostfixContinuation(k parser.TokenKind) bool {
	return k == parser.TokIdent || k == parser.TokRParen || k == parser.TokRBracket
}

func matchingOpenBackward(tokens []parser.Token, closeIdx int, openKind, closeKind parser.TokenKind) int {
	depth := 0

	for i := closeIdx; i >= 0; i-- {
		switch tokens[i].Kind {
		case closeKind:
			depth++
		case openKind:
			depth--
			if depth == 0 {
				return i
			}
		default:
		}
	}

	return -1
}

// createObjectComponent resolves a literal `createObject("component", "Comp")`
// call to its component path, or "" if the arguments are not a literal CFC.
func (r *Resolver) createObjectComponent(args, baseDir string) string {
	pieces := producerSplit(producerTokens(args))
	if len(pieces) != 2 || !strings.EqualFold(diString(pieces[0]), "component") {
		return ""
	}

	comp := diString(pieces[1])
	if comp == "" || strings.ContainsAny(comp, "#|@") {
		return ""
	}

	if path := r.ComponentPath(comp, baseDir); path != "" {
		return path
	}

	return comp
}

func preservesStructValues(method string) bool {
	switch strings.ToLower(method) {
	case "filter", "duplicate", "copy":
		return true
	default:
		return false
	}
}

func globalPreservesStructValues(method string) bool {
	switch strings.ToLower(method) {
	case "structfilter", "duplicate", "structcopy":
		return true
	default:
		return false
	}
}
