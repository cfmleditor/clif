package resolve

import (
	"iter"
	"slices"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// maxAppendedValues bounds the appends read for one array, and
// maxAppendedDepth how deep one array's values may be read through another's:
// each value is typed in turn.
const (
	maxAppendedValues = 16
	maxAppendedDepth  = 3
)

// appendedElement is the component each element of name holds, a local array
// the function around line header starts with a literal or arrayNew() and fills
// itself: arrayAppend( rows, value ), rows.append( value ) or rows[ i ] = value.
// Every value must be typed and every other use of the array must leave its
// elements alone (readsArray); otherwise it may hold anything, and the
// answer is "".
func (r *Resolver) appendedElement(name, rhs string, header int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	if depth > maxAppendedDepth || !startsArray(producerTokens(rhs)) {
		return ""
	}

	scope, ok := enclosingScope(pr, conv.Uint32(header))
	if !ok || !pr.FuncDeclaresLocal(scope.Start, scope.End, name) {
		return ""
	}

	values, _ := pr.Memo("resolve.appendedValues\x00"+strconv.Itoa(scope.Start)+"\x00"+strings.ToLower(name), func() any {
		return appendedValues(significantTokens(sourceText(pr.Content, scope.Start, scope.End+1)), name)
	}).([]appendValue)

	return r.valuesComponent(values, scope.Start, caller, pr, baseDir, depth)
}

// valuesComponent is the components values are, as alternatives, or "" unless
// each is known. Their lines count from 1 at the file's line start.
func (r *Resolver) valuesComponent(values []appendValue, start int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	var comps []string

	for _, v := range values {
		comp := r.argumentExprComponent(v.tokens, conv.Uint32(start+int(v.line)-1), caller, pr, baseDir, lookupCtx{depth: depth + 1})
		if comp == "" || strings.HasPrefix(comp, "$") {
			return ""
		}

		comps = append(comps, strings.Split(comp, "|")...)
	}

	comps = r.distinctComponents(comps, baseDir)
	slices.Sort(comps)

	return strings.Join(comps, "|")
}

// startsArray reports whether an assigned value is a whole array literal or
// arrayNew( … ).
func startsArray(rhs []parser.Token) bool {
	if len(rhs) == 0 {
		return false
	}

	return rhs[0].Kind == parser.TokLBracket || isWord(rhs[0], "arrayNew")
}

// valueOf is the value tokens are, or ok=false when there is none.
func valueOf(tokens []parser.Token) (appendValue, bool) {
	if len(tokens) == 0 {
		return appendValue{}, false
	}

	return appendValue{tokens: tokens, line: conv.Uint32(int(tokens[0].Line))}, true
}

// statementValue is the value assigned by the `=` at tokens[eq].
func statementValue(tokens []parser.Token, eq int) []parser.Token {
	return returnExpr(tokens, eq+1, len(tokens))
}

// localUses yields the index of each use of the function's local name in its
// tokens, and the index the use starts at, before a `local.`.
func localUses(tokens []parser.Token, name string) iter.Seq2[int, int] {
	return func(yield func(int, int) bool) {
		for i := range tokens {
			if tokens[i].Kind != parser.TokIdent || !strings.EqualFold(tokens[i].Value, name) {
				continue
			}

			first := i

			if i > 0 && tokens[i-1].Kind == parser.TokDot {
				if i < 2 || !isWord(tokens[i-2], "local") {
					continue
				}

				first = i - 2
			}

			if !yield(i, first) {
				return
			}
		}
	}
}

// handedOver reports whether the tokens give the local name to code that is
// not theirs to read: an included template, a tag's attribute, `data="#rows#"`,
// or a tag that sets it, `name="rows"`.
func handedOver(tokens []parser.Token, name string) bool {
	for i, t := range tokens {
		if isWord(t, "include") || isWord(t, "cfinclude") {
			if i == 0 || tokens[i-1].Kind != parser.TokDot {
				return true
			}
		}

		if t.Kind != parser.TokString || len(t.Value) < 2 || i < 2 || tokens[i-1].Kind != parser.TokEquals || tokens[i-2].Kind != parser.TokIdent {
			continue
		}

		value := strings.TrimSpace(t.Value[1 : len(t.Value)-1])
		attr := strings.ToLower(tokens[i-2].Value)

		if inner, ok := strings.CutPrefix(value, "#"); ok {
			if strings.EqualFold(localPart(strings.TrimSuffix(inner, "#")), name) && attr != "array" && attr != "collection" {
				return true
			}
		} else if strings.EqualFold(localPart(value), name) && settingAttrs[attr] {
			return true
		}
	}

	return false
}

// localPart is a name without its `local.`.
func localPart(name string) string {
	name = strings.TrimSpace(name)
	if lex.HasPrefixFold(name, "local.") {
		return name[len("local."):]
	}

	return name
}

// settingAttrs are the tag attributes that name a variable the tag sets.
var settingAttrs = map[string]bool{
	"name": true, "result": true, "variable": true, "returnvariable": true, "item": true, "index": true, "key": true, "value": true, "query": true,
}

// appendedValues is every value tokens, a function's, put in the array name,
// or nil when they use it in a way that may put anything else in it.
func appendedValues(tokens []parser.Token, name string) []appendValue {
	if handedOver(tokens, name) {
		return nil
	}

	var values []appendValue

	for i, first := range localUses(tokens, name) {
		added, ok := arrayUse(tokens, i, first)
		if !ok || len(values)+len(added) > maxAppendedValues {
			return nil
		}

		values = append(values, added...)
	}

	return values
}

// arrayUse is the values the use of an array at tokens[i], which starts at
// first, puts in it. ok is false for one that may put others in it.
func arrayUse(tokens []parser.Token, i, first int) (values []appendValue, ok bool) {
	one := func(expr []parser.Token) ([]appendValue, bool) {
		v, given := valueOf(expr)

		return []appendValue{v}, given
	}

	switch {
	case i+1 < len(tokens) && isWord(tokens[i+1], "in"):
		return nil, false // the variable of a loop
	case isAssignedAt(tokens, i+1):
		if tokens[i+1].Kind != parser.TokEquals {
			return nil, false
		}

		return literalElements(statementValue(tokens, i+1))
	case i+1 < len(tokens) && tokens[i+1].Kind == parser.TokLBracket:
		last := matchingBracket(tokens, i+1)
		if last < 0 {
			return nil, false
		}

		if isAssignedAt(tokens, last+1) {
			if tokens[last+1].Kind != parser.TokEquals {
				return nil, false
			}

			return one(statementValue(tokens, last+1))
		}

		return nil, true
	case i+3 < len(tokens) && tokens[i+1].Kind == parser.TokDot && isWord(tokens[i+2], "append") && tokens[i+3].Kind == parser.TokLParen:
		args, closed := callArgs(tokens, i+3)
		if !closed || len(args) != 1 {
			return nil, false // merges another array in, or a named argument may
		}

		return one(args[0])
	case first >= 2 && tokens[first-1].Kind == parser.TokLParen && isWord(tokens[first-2], "arrayAppend"):
		args, closed := callArgs(tokens, first-1)
		if !closed || len(args) != 2 {
			return nil, false
		}

		return one(args[1])
	default:
		return nil, readsArray(tokens, i, first)
	}
}

// readsArray reports whether the use of an array at tokens[i], which starts at
// first, is one known only to read it. `other = rows` and `fill( rows )` are
// not: Lucee passes and assigns an array by reference.
func readsArray(tokens []parser.Token, i, first int) bool {
	if i+3 < len(tokens) && tokens[i+1].Kind == parser.TokDot {
		return tokens[i+3].Kind == parser.TokLParen && readOnlyMembers[strings.ToLower(tokens[i+2].Value)]
	}

	if first == 0 {
		return false
	}

	prev := tokens[first-1]
	if isWord(prev, "in") || isWord(prev, "return") || isWord(prev, "cfreturn") {
		return true
	}

	return prev.Kind == parser.TokLParen && first >= 2 && readOnlyFunctions[strings.ToLower(tokens[first-2].Value)] &&
		(first < 3 || tokens[first-3].Kind != parser.TokDot)
}

// literalElements is the elements of an array literal, none for arrayNew( … ).
// ok is false for any other value, and for a spread.
func literalElements(expr []parser.Token) (values []appendValue, ok bool) {
	if len(expr) < 2 || !startsArray(expr) {
		return nil, false
	}

	if expr[0].Kind != parser.TokLBracket {
		return nil, expr[1].Kind == parser.TokLParen && matchingParen(expr, 1) == len(expr)-1
	}

	if matchingBracket(expr, 0) != len(expr)-1 {
		return nil, false
	}

	if len(expr) == 2 {
		return nil, true
	}

	for _, piece := range producerSplit(expr[1 : len(expr)-1]) {
		v, given := valueOf(piece)
		if !given || piece[0].Kind == parser.TokDot {
			return nil, false
		}

		values = append(values, v)
	}

	return values, true
}
