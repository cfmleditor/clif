package parser

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// ReturnedQueryColumns infers the column list of a query returned by funcName
// in content. It checks direct `return queryNew(...)`, `return queryExecute(...)`,
// and `return q` / `<cfreturn q>` where q is a query declared earlier in the
// function (`<cfquery name="q">`, `queryExecute`, `queryNew`).
//
// Returns (nil, false) when the function has no returns, returns a dynamic /
// `SELECT *` query, or has multiple return paths that disagree.
func ReturnedQueryColumns(content, funcName string) (columns []string, ok bool) {
	if funcName == "" || !MayDeclareQuery(content) {
		return nil, false
	}

	spans := FunctionSpansOf("", content)
	target, found := FunctionSpanNamed(spans, funcName)

	if !found || target == nil || target.Start >= target.End || target.End > len(content) {
		return nil, false
	}

	scope := &QueryScope{From: target.Start, To: target.End}
	script := isScriptFile(content)

	var (
		foundAny bool
		result   []string
	)

	record := func(cols []string, known bool) bool {
		if !known || len(cols) == 0 {
			return false
		}

		if !foundAny {
			foundAny = true
			result = cols

			return true
		}

		return slices.EqualFunc(result, cols, strings.EqualFold)
	}

	// 1. Tag `<cfreturn expr>` inside the function span.
	if !script {
		for _, tag := range CFTags(content[target.Start:target.End], "cfreturn") {
			expr := strings.TrimSpace(tagReturnExpr(content[target.Start+tag.Start : target.Start+tag.End]))
			if expr == "" {
				return nil, false
			}

			cols, known := queryColumnsFromReturnExpr(content, expr, target.Start+tag.Start, scope)
			if !record(cols, known) {
				return nil, false
			}
		}
	}

	// 2. Script `return expr` statements at top-level function depth (skipping
	// nested closures / arrow functions so their returns do not count as the
	// outer function's return).
	sc, base := sourceScannerRange(content, target.Start, target.End, script)
	if !scanScriptReturns(content, sc, base, scope, record) {
		return nil, false
	}

	if !foundAny {
		return nil, false
	}

	return result, true
}

func scanScriptReturns(content string, sc *Scanner, base int, scope *QueryScope, record func([]string, bool) bool) bool {
	var (
		nestedStarts []int
		braceDepth   int
		pendingFunc  bool
		prev         Token
	)

	for t := sc.NextSkipComments(); t.Kind != TokEOF; prev, t = t, sc.NextSkipComments() {
		switch t.Kind {
		case TokIdent:
			if strings.EqualFold(t.Value, "function") && base+t.Offset > scope.From+len("function") {
				pendingFunc = true
			} else if strings.EqualFold(t.Value, "return") && len(nestedStarts) == 0 && prev.Kind != TokDot {
				cols, known := scanReturnRHS(content, sc, base, base+t.Offset, scope)
				if !record(cols, known) {
					return false
				}
			}
		case TokLBrace:
			braceDepth++
			if pendingFunc {
				nestedStarts = append(nestedStarts, braceDepth)
				pendingFunc = false
			}
		case TokRBrace:
			if braceDepth > 0 {
				braceDepth--
			}

			for len(nestedStarts) > 0 && braceDepth < nestedStarts[len(nestedStarts)-1] {
				nestedStarts = nestedStarts[:len(nestedStarts)-1]
			}
		case TokSemicolon:
			pendingFunc = false
		default:
		}
	}

	return true
}

func scanReturnRHS(content string, sc *Scanner, base, retOff int, scope *QueryScope) ([]string, bool) {
	first := sc.NextSkipComments()
	if first.Kind != TokIdent {
		return nil, false
	}

	next := sc.PeekSkipComments()
	// Direct call: `return queryNew("a,b")` or `return queryExecute("SELECT a, b FROM t")`.
	if next.Kind == TokLParen {
		if !strings.EqualFold(first.Value, "queryNew") && !strings.EqualFold(first.Value, "queryExecute") {
			return nil, false
		}

		sc.NextSkipComments() // (

		arg := sc.NextSkipComments()
		if arg.Kind != TokString || len(arg.Value) < 2 {
			return nil, false
		}

		if p := sc.PeekSkipComments(); p.Kind != TokComma && p.Kind != TokRParen {
			return nil, false
		}

		if !endsQueryCall(sc, 1) {
			return nil, false
		}

		text := arg.Value[1 : len(arg.Value)-1]
		if strings.EqualFold(first.Value, "queryNew") {
			cols := splitColumnList(text)

			return cols, len(cols) > 0 && !strings.Contains(text, "#")
		}

		cols, known := sqlSelectColumns(text)

		if returnsNoQuery(callTail(content, base+sc.Pos())) {
			return nil, false
		}

		return cols, known && len(cols) > 0
	}

	// Variable reference: `return q;` or `return local.q;` / `return variables.q;`.
	varName := first.Value

	if next.Kind == TokDot {
		sc.NextSkipComments() // .

		member := sc.NextSkipComments()
		if member.Kind != TokIdent {
			return nil, false
		}

		varName = first.Value + "." + member.Value
	}

	if after := sc.PeekSkipComments(); after.Kind == TokLParen || after.Kind == TokDot || after.Kind == TokLBracket {
		return nil, false
	}

	return DeclaredQueryColumns(content, varName, retOff, scope)
}

func queryColumnsFromReturnExpr(content, expr string, retOff int, scope *QueryScope) ([]string, bool) {
	sc := NewScanner(expr)

	return scanReturnRHS(content, sc, retOff, retOff, scope)
}

func tagReturnExpr(tagText string) string {
	// Strip `<cfreturn` prefix and trailing `>` / `/>`.
	if len(tagText) < len("<cfreturn>") {
		return ""
	}

	body := tagText[len("<cfreturn"):]
	body = strings.TrimSuffix(strings.TrimSpace(body), ">")
	body = strings.TrimSuffix(strings.TrimSpace(body), "/")

	return strings.TrimSpace(body)
}

// QuerySourceCall finds the latest assignment to name before offset before
// (within scope, nil for the whole file) whose right-hand side is a call
// `method(...)` or `receiver.method(...)` (including `variables.svc.method(...)`).
//
// Returns ("", "", false) if name was never assigned a call or was later
// reassigned to a non-call expression before `before`.
func QuerySourceCall(content, name string, before int, scope *QueryScope) (receiver, method string, ok bool) {
	if name == "" {
		return "", "", false
	}

	qualifier, variable, qualified := strings.Cut(name, ".")
	if qualified {
		name = variable
	}

	from, to := 0, len(content)
	if scope != nil && scope.To > 0 {
		from, to = scope.From, scope.To
	}

	limit := min(to, before)
	if limit <= from || !mayAssignCallTo(content[from:limit], name) {
		return "", "", false
	}

	inSkip := scope.skips
	sc, base := sourceScannerRange(content, from, limit, isScriptFile(content))

	var (
		prev, owner, last Token
		inLabel           bool
		best              = -1
	)

	read := func() Token {
		t := sc.NextSkipComments()
		prev, owner, last = last, prev, t

		switch {
		case t.Kind == TokIdent && (strings.EqualFold(t.Value, "case") || strings.EqualFold(t.Value, "default")):
			inLabel = true
		case t.Kind == TokSemicolon || t.Kind == TokLBrace || t.Kind == TokRBrace:
			inLabel = false
		}

		return t
	}

	for t := read(); t.Kind != TokEOF; t = read() {
		if base+t.Offset >= before {
			break
		}

		if t.Kind != TokIdent || !strings.EqualFold(t.Value, name) || inSkip(base+t.Offset) {
			continue
		}

		if !queryAssignmentScopeMatches(prev, owner, qualifier, qualified) {
			continue
		}

		if sc.PeekSkipComments().Kind != TokEquals || !assignsAt(prev, owner, inLabel) {
			continue
		}

		start := base + t.Offset
		eq := read() // =

		if next := sc.PeekSkipComments(); (next.Kind == TokEquals || next.Kind == TokGT) && next.Offset == eq.Offset+1 {
			continue
		}

		r, m, matched := readSimpleCallTarget(read, sc)

		if start > best {
			best = start
			receiver, method, ok = r, m, matched
		}
	}

	return receiver, method, ok
}

func readSimpleCallTarget(read func() Token, sc *Scanner) (receiver, method string, ok bool) {
	first := read()
	if first.Kind != TokIdent {
		return "", "", false
	}

	parts := []string{first.Value}

	for sc.PeekSkipComments().Kind == TokDot {
		read() // .

		seg := read()
		if seg.Kind != TokIdent {
			return "", "", false
		}

		parts = append(parts, seg.Value)
	}

	if sc.PeekSkipComments().Kind != TokLParen || !endsQueryCall(sc, 0) {
		return "", "", false
	}

	if len(parts) == 1 {
		if lex.IsWord(parts[0][0]) {
			return "", parts[0], true
		}

		return "", "", false
	}

	return strings.Join(parts[:len(parts)-1], "."), parts[len(parts)-1], true
}

// endsQueryCall looks ahead without disturbing assignment scanning. A property,
// index or operator following the call can change the type of the expression.
func endsQueryCall(scanner *Scanner, depth int) bool {
	sc := *scanner
	for {
		switch sc.NextSkipComments().Kind {
		case TokEOF:
			return false
		case TokLParen:
			depth++
		case TokRParen:
			depth--
			if depth == 0 {
				switch sc.NextSkipComments().Kind {
				case TokSemicolon, TokRBrace, TokEOF:
					return true
				default:
					return false
				}
			}
		default:
		}
	}
}

// mayAssignCallTo is a zero-allocation byte pre-check for QuerySourceCall:
// it reports whether window contains `name = ...(` (with word boundaries on
// name and `=` not part of `==` or `=>`), so dot-completion on ordinary
// receivers (parameters, properties, unscoped refs) skips tokenization.
func mayAssignCallTo(window, name string) bool {
	if !strings.Contains(window, "=") || !strings.Contains(window, "(") {
		return false
	}

	nLen := len(name)

	for pos := 0; pos+nLen <= len(window); {
		rel := IndexFold(window[pos:], name)
		if rel < 0 {
			return false
		}

		idx := pos + rel
		end := idx + nLen
		pos = idx + 1

		if idx > 0 && lex.IsIdent(window[idx-1]) {
			continue
		}

		if end < len(window) && lex.IsIdent(window[end]) {
			continue
		}

		j := lex.SkipSpace(window, end)
		if j >= len(window) || window[j] != '=' {
			continue
		}

		if j+1 < len(window) && (window[j+1] == '=' || window[j+1] == '>') {
			continue
		}

		if strings.IndexByte(window[j+1:], '(') >= 0 {
			return true
		}
	}

	return false
}
