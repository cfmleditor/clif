package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/parser"
)

// threadAttributeComponent types `attributes.<attr>` inside a script
// `thread name="..." attr=expr { ... }` block from the variable passed as
// `attr` in the enclosing thread header.
func (r *Resolver) threadAttributeComponent(pr *parser.ParseResult, variable string, call *parser.CallSite) string {
	if pr == nil || call == nil || !call.HasSpan || int(call.StartByte) > len(pr.Content) {
		return ""
	}

	prefix, attr, ok := strings.Cut(variable, ".")
	if !ok || !strings.EqualFold(prefix, "attributes") || !isIdent(attr) {
		return ""
	}

	tokens := r.fileTokens(pr)
	callOff := int(call.StartByte)

	// Find the innermost enclosing `thread ... { ... }` block containing callOff.
	bestOpen, bestThread := -1, -1

	for i := range tokens {
		if tokens[i].Offset >= callOff {
			break
		}

		if tokens[i].Kind != parser.TokIdent || !strings.EqualFold(tokens[i].Value, "thread") {
			continue
		}

		// Skip member accesses (`foo.thread`) or `thread.x = ...`.
		if i > 0 && tokens[i-1].Kind == parser.TokDot {
			continue
		}

		open := threadHeaderOpenBrace(tokens, i)
		if open < 0 {
			continue
		}

		closeBrace := producerGroupEnd(tokens, open, parser.TokLBrace, parser.TokRBrace)
		if closeBrace < 0 {
			continue
		}

		if tokens[open].Offset < callOff && callOff < tokens[closeBrace].Offset {
			if bestOpen < 0 || tokens[open].Offset > tokens[bestOpen].Offset {
				bestOpen = open
				bestThread = i
			}
		}
	}

	if bestThread < 0 {
		return ""
	}

	rhs := threadAttributeValue(tokens[bestThread+1:bestOpen], attr)
	if rhs == "" {
		return ""
	}

	threadLine := conv.Uint32(int(tokens[bestThread].Line))
	lookupVar := parser.StripReceiverScope(rhs)
	scope := parser.ReceiverRefScope(rhs)

	if ref := funcScopedRef(pr, threadLine, lookupVar, scope, call); ref != nil {
		return ref.Component
	}

	if ref := fileRefAfterDefault(pr, threadLine, rhs, lookupVar, scope, "", nil, nil); ref != nil {
		return ref.Component
	}

	return ""
}

// threadHeaderOpenBrace returns the index of the `{` opening a script `thread`
// block starting at tokens[start], or -1 if this `thread` token does not open one.
func threadHeaderOpenBrace(tokens []parser.Token, start int) int {
	for i := start + 1; i < len(tokens); i++ {
		switch tokens[i].Kind {
		case parser.TokLBrace:
			return i
		case parser.TokSemicolon, parser.TokRBrace:
			return -1
		case parser.TokLParen:
			end := producerGroupEnd(tokens, i, parser.TokLParen, parser.TokRParen)
			if end < 0 {
				return -1
			}

			i = end
		case parser.TokLBracket:
			end := producerGroupEnd(tokens, i, parser.TokLBracket, parser.TokRBracket)
			if end < 0 {
				return -1
			}

			i = end
		default:
		}
	}

	return -1
}

// threadAttributeValue finds `attr = <dottedPath>` inside a script `thread`
// header's attribute tokens and returns `<dottedPath>`, or "" if not found or
// not a simple variable path.
func threadAttributeValue(header []parser.Token, attr string) string {
	for i := 0; i+2 < len(header); i++ {
		if header[i].Kind != parser.TokIdent || !strings.EqualFold(header[i].Value, attr) {
			continue
		}

		if i > 0 && header[i-1].Kind == parser.TokDot {
			continue
		}

		if header[i+1].Kind != parser.TokEquals {
			continue
		}

		// Collect the dotted variable path after `=`: `barrier`, `local.barrier`, etc.
		j := i + 2
		if header[j].Kind != parser.TokIdent {
			return ""
		}

		end := j + 1
		for end+1 < len(header) && header[end].Kind == parser.TokDot && header[end+1].Kind == parser.TokIdent {
			end += 2
		}

		// Reject if the RHS continues with an operator, call, or index.
		if end < len(header) {
			next := header[end]
			if next.Kind == parser.TokLParen || next.Kind == parser.TokLBracket || next.Kind == parser.TokDot || next.Value == "&" || next.Value == "+" {
				return ""
			}
		}

		return producerPath(header[j:end])
	}

	return ""
}
