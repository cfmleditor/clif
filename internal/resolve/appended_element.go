package resolve

import (
	"slices"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/parser"
)

// maxAppendedValues bounds the appends read for one array, and
// maxAppendedDepth how deep one array's values may be read through another's:
// each value is typed in turn.
const (
	maxAppendedValues = 16
	maxAppendedDepth  = 3
)

// appendedElement is the component each element of name holds, an array the
// function around line header starts empty, `rows = []`, and fills itself with
// arrayAppend( rows, value ) or rows.append( value ). Every value must be
// typed and every other use of the array must leave its elements alone
// (referenceAccounted); otherwise it may hold anything, and the answer is "".
func (r *Resolver) appendedElement(name, rhs string, header int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	if depth > maxAppendedDepth || !startsEmptyArray(rhs) {
		return ""
	}

	scope, ok := enclosingScope(pr, conv.Uint32(header))
	if !ok {
		return ""
	}

	values, _ := pr.Memo("resolve.appendedValues\x00"+strconv.Itoa(scope.Start)+"\x00"+strings.ToLower(name), func() any {
		return appendedValues(significantTokens(sourceText(pr.Content, scope.Start, scope.End+1)), name)
	}).([]appendValue)

	var comps []string

	for _, v := range values {
		comp := r.argumentExprComponent(v.tokens, conv.Uint32(scope.Start+int(v.line)-1), caller, pr, baseDir, lookupCtx{depth: depth + 1})
		if comp == "" || strings.HasPrefix(comp, "$") {
			return ""
		}

		comps = append(comps, strings.Split(comp, "|")...)
	}

	comps = r.distinctComponents(comps, baseDir)
	slices.Sort(comps)

	return strings.Join(comps, "|")
}

// startsEmptyArray reports whether rhs is `[]`, arrayNew() or arrayNew( 1 ).
func startsEmptyArray(rhs string) bool {
	switch strings.ToLower(strings.Join(strings.Fields(strings.TrimSuffix(strings.TrimSpace(rhs), ";")), "")) {
	case "[]", "arraynew()", "arraynew(1)":
		return true
	default:
		return false
	}
}

// appendedValues is every value tokens, a function's, append to name, or nil
// when they use the array in a way that may put anything else in it.
func appendedValues(tokens []parser.Token, name string) []appendValue {
	var values []appendValue

	for i := range tokens {
		if tokens[i].Kind != parser.TokIdent || i > 0 && tokens[i-1].Kind == parser.TokDot && !isWord(tokens[max(i-2, 0)], "local") {
			continue
		}

		if !strings.EqualFold(tokens[i].Value, name) {
			continue
		}

		value, appends, ok := appendAt(tokens, i)

		switch {
		case !ok || !appends && !referenceAccounted(tokens, i, i+1, false):
			return nil
		case appends:
			values = append(values, value)
		}

		if len(values) > maxAppendedValues {
			return nil
		}
	}

	return values
}

// appendAt reads the append the array named at tokens[i] is the target of:
// its value, and whether there is one. ok is false for an append of more than
// one value, or that merges another array in.
func appendAt(tokens []parser.Token, i int) (value appendValue, appends, ok bool) {
	open := -1

	switch {
	case i+3 < len(tokens) && tokens[i+1].Kind == parser.TokDot && isWord(tokens[i+2], "append") && tokens[i+3].Kind == parser.TokLParen:
		open = i + 3
	default:
		first := i // `local.rows` is the array too
		if i >= 2 && tokens[i-1].Kind == parser.TokDot {
			first = i - 2
		}

		if first >= 2 && tokens[first-1].Kind == parser.TokLParen && isWord(tokens[first-2], "arrayAppend") {
			open = first - 1
		}
	}

	if open < 0 {
		return appendValue{}, false, true
	}

	args, closed := callArgs(tokens, open)
	if closed && tokens[open-1].Kind == parser.TokIdent && isWord(tokens[open-1], "arrayAppend") {
		args = args[1:]
	}

	if !closed || len(args) != 1 || len(args[0]) == 0 {
		return appendValue{}, true, false
	}

	return appendValue{tokens: args[0], line: conv.Uint32(int(args[0][0].Line))}, true, true
}
