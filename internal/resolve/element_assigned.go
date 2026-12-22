package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// A value stored under a key is read back under the same key:
//
//	run[ name ] = getRun( … );
//	run[ name ].acquire();
//
// The parse types a plain variable from its assignment, but an element has no
// name of its own, so `run[ name ]` was "has no component ref" however plainly
// the line above typed it. elementAssigned reads the element as the variable
// it would be: the writes of the same base under the same key text before the
// call, in the same function, each right-hand side typed as the parse types a
// plain assignment's. An argument expression that is an element read
// (elementArgument) is read the same way, for caller inference.
//
// It is conservative on purpose. The key is compared as written (case and
// space aside), not evaluated, so `pages[ i ]` and `pages[ i + 1 ]` are
// different elements; every write must type, and alike; a write of the base
// itself or of a name the key reads between the last write and the call stops
// it; and it runs after every other step, so it never overrides an answer
// something else gave.

// elementAssigned is the component the element receiver variable holds
// (elementHeld), or "".
func (r *Resolver) elementAssigned(variable string, line uint32, caller string, call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	if pr == nil || ctx.depth >= maxAssignedDepth {
		return ""
	}

	base, key, ok := elementReceiver(variable, pr.Content, call)
	if !ok {
		return ""
	}

	return r.elementHeld(variable, base, key, line, caller, pr, baseDir, tr, ctx)
}

// elementArgument is the component the element read a caller passes holds,
// `fn( table = tables[ name ] )`, or "" when the expression is not one read.
func (r *Resolver) elementArgument(expr []parser.Token, line uint32, caller string, pr *parser.ParseResult, baseDir string, ctx lookupCtx) string {
	if pr == nil || ctx.depth >= maxAssignedDepth {
		return ""
	}

	base, key, ok := elementExpr(expr)
	if !ok {
		return ""
	}

	return r.elementHeld(base+"["+key+"]", base, key, line, caller, pr, baseDir, nil, ctx)
}

// elementHeld is what base[ key ] holds at line: what the earlier writes of the
// same element in the enclosing function write it (elementWrites); failing
// those, for a key built around literal text (`"row" & n & "Table"`), what
// every write in the file of a member of base the key can name writes it
// (computedMemberWrites). Every write must type, and type alike: the writes
// are read without their flow, so one in another branch (a placeholder struct
// where a construction failed) may be the one that reached the call.
func (r *Resolver) elementHeld(variable, base, key string, line uint32, caller string, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	writes := elementWrites(pr, base, key, line)

	how := "the same element"

	if len(writes) == 0 {
		writes = computedMemberWrites(pr, base, key)
		how = "every member of " + base + " its key can name"
	}

	if len(writes) == 0 {
		return ""
	}

	answer := ""

	for _, w := range writes {
		rhs := strings.TrimSpace(w.ValueText(pr.Content))

		// A member written in another function is typed there.
		at := caller
		if scope, ok := enclosingScope(pr, conv.Uint32(w.Line)); ok {
			at = scope.Name
		} else if _, inFunc := enclosingScope(pr, line); inFunc {
			at = ""
		}

		comp := ""
		if rhs != "" {
			comp = r.elementValue(strings.TrimSpace(w.Target), rhs, conv.Uint32(w.Line), at, pr, baseDir, tr, ctx)
		}

		if comp == "" || answer != "" && !strings.EqualFold(comp, answer) {
			tr.addf("%q: %s is written on line %d with a value that does not type as the other writes do", variable, strings.TrimSpace(w.Target), w.Line+1)

			return ""
		}

		answer = comp
	}

	last := writes[len(writes)-1]
	tr.addf("resolved %q to %q: what %s is written (%d writes of %s, the last on line %d)", variable, answer, strings.TrimSpace(last.Target), len(writes), how, last.Line+1)

	return answer
}

// computedMemberWrites are the plain writes anywhere in pr of a member of base
// that the computed key can name: a key concatenating quoted literals and
// other expressions, starting with a literal (`"row" & n & "Table"`), names
// the members whose names fit the literals in order, with anything between
// them (base.rowTotalTable, base[ "rowLeftTable" ]). A write under the same
// key text counts too. None when the key is not such a concatenation.
func computedMemberWrites(pr *parser.ParseResult, base, key string) []*parser.Assignment {
	pieces, ok := keyPieces(key)
	if !ok {
		return nil
	}

	baseSteps := targetSteps(base)
	n := len(baseSteps)
	want := normalElementKey(key)

	var found []*parser.Assignment

	as := pr.Assignments()

	for i := range as {
		a := &as[i]
		if a.Op != parser.AssignSet {
			continue
		}

		steps := targetSteps(strings.TrimSpace(a.Target))
		if len(steps) != n+1 || !foldEqual(steps[:n], baseSteps) {
			continue
		}

		last := steps[n]

		name := last
		if strings.HasPrefix(last, "[") {
			inner := strings.TrimSpace(last[1 : len(last)-1])
			if normalElementKey(inner) == want {
				found = append(found, a)

				continue
			}

			lit, isLit := quotedLiteral(inner)
			if !isLit {
				continue
			}

			name = lit
		}

		if isIdent(name) && wildMatch(name, pieces) {
			found = append(found, a)
		}
	}

	return found
}

// keyPieces splits a computed key, literals joined with & to other
// expressions, into the literal runs between its wildcards: `"row" & n &
// "Table"` is row, Table. It must start with a literal and hold something
// else; a literal interpolating (#) is not one.
func keyPieces(key string) ([]string, bool) {
	parts := splitTopLevel(key, '&')
	if len(parts) < 2 {
		return nil, false
	}

	pieces := []string{""}
	wild := false

	for i, part := range parts {
		lit, isLit := quotedLiteral(strings.TrimSpace(part))
		if isLit && strings.Contains(lit, "#") {
			return nil, false
		}

		switch {
		case isLit:
			pieces[len(pieces)-1] += lit
		case i == 0:
			return nil, false
		default:
			if pieces[len(pieces)-1] != "" {
				pieces = append(pieces, "")
			}

			wild = true
		}
	}

	if !wild || pieces[0] == "" {
		return nil, false
	}

	return pieces, true
}

// wildMatch reports whether name is pieces joined by runs of anything,
// ignoring case: the first piece starts it and the last ends it.
func wildMatch(name string, pieces []string) bool {
	lower := strings.ToLower(name)

	first := strings.ToLower(pieces[0])
	if !strings.HasPrefix(lower, first) {
		return false
	}

	pos := len(first)
	lastPiece := strings.ToLower(pieces[len(pieces)-1])

	for _, piece := range pieces[1 : len(pieces)-1] {
		at := strings.Index(lower[pos:], strings.ToLower(piece))
		if at < 0 {
			return false
		}

		pos += at + len(piece)
	}

	return len(lower)-pos >= len(lastPiece) && strings.HasSuffix(lower, lastPiece)
}

// quotedLiteral is the text of s when s is one quoted string and nothing
// else.
func quotedLiteral(s string) (string, bool) {
	if len(s) < 2 || s[0] != '"' && s[0] != '\'' || s[len(s)-1] != s[0] || strings.IndexByte(s[1:len(s)-1], s[0]) >= 0 {
		return "", false
	}

	return s[1 : len(s)-1], true
}

// splitTopLevel splits s at each sep outside quotes and brackets.
func splitTopLevel(s string, sep byte) []string {
	var parts []string

	depth, start := 0, 0

	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"', '\'':
			end := strings.IndexByte(s[i+1:], c)
			if end < 0 {
				return nil
			}

			i += end + 1
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		default:
			if c == sep && depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}

	return append(parts, s[start:])
}

// elementExpr is the base and key text of a token expression that is one
// element read and nothing else: `tables[ name ]`, `request[ "a" & b ]`.
func elementExpr(expr []parser.Token) (base, key string, ok bool) {
	open := slices.IndexFunc(expr, func(t parser.Token) bool { return t.Kind == parser.TokLBracket })
	if open < 1 || expr[len(expr)-1].Kind != parser.TokRBracket || producerPath(expr[:open]) == "" {
		return "", "", false
	}

	if producerGroupEnd(expr, open, parser.TokLBracket, parser.TokRBracket) != len(expr)-1 || open+1 >= len(expr)-1 {
		return "", "", false
	}

	return strings.ReplaceAll(producerText(expr[:open]), " ", ""), producerText(expr[open+1 : len(expr)-1]), true
}

// elementValue types rhs, the value written to the element elem at line, as
// the parse types a plain assignment's: a construction, a Java object, a
// configured resolver's match, then the call chain's declared returns.
func (r *Resolver) elementValue(elem, rhs string, line uint32, caller string, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	// `new X()` or createObject( "component", "X" ), with or without an
	// init(). A path computed at run time is dynamic, as the parse reads it.
	if path := createdOnly(rhs); path != "" {
		if strings.Contains(path, "#") {
			return "$any"
		}

		return r.ComponentPath(path, baseDir)
	}

	// A computed component path with more than an init() chained on it.
	if m := createdComponent(rhs); m != nil && strings.Contains(m[1], "#") {
		return "$any"
	}

	// A Java object, and whatever is called on it, is opaque to the parse.
	if isJavaObject(rhs) {
		return "$any"
	}

	if _, calls, isCall := callChain(rhs); isCall {
		// The parse asks the configured resolvers of the whole chain first.
		if comp, _, _ := parser.ResolveFromCallMatch(rhs, r.Resolvers); comp != "" {
			return comp
		}

		if comp := r.typeCallExpr(rhs, line, caller, pr, baseDir, lookupCtx{depth: ctx.depth, leaf: ctx.leaf, callers: ctx.callers}, true); comp != "" {
			return comp
		}

		// A function of this file, or one it inherits, whose declared or
		// inferred return is dynamic: what it hands back is, too.
		if len(calls) == 1 {
			if recv, _, _ := callChain(rhs); recv == "" {
				if def := r.bareFunc(calls[0].name, pr, baseDir, caller); def != nil && r.ReturnComponentOf(def) == "$any" {
					return "$any"
				}
			}
		}

		return ""
	}

	// A conditional, a duplicate, a keyed read: the shapes a plain
	// assignment's right-hand side is read for.
	return r.assignedShape(elem, rhs, line, line, 0, caller, pr, baseDir, tr, lookupCtx{depth: ctx.depth + 1, leaf: ctx.leaf, callers: ctx.callers})
}

// elementWrites are the plain writes (`=`) of base[ key ] on lines before
// line, inside the function holding line (or, outside every function, outside
// them all), in the order they are written; none when base or a name the key
// reads is written between the last of them and line.
func elementWrites(pr *parser.ParseResult, base, key string, line uint32) []*parser.Assignment {
	scope, inFunc := enclosingScope(pr, line)

	sameScope := func(at int) bool {
		s, in := enclosingScope(pr, conv.Uint32(at))

		return in == inFunc && (!in || s.Start == scope.Start && s.End == scope.End)
	}

	as := pr.Assignments()
	want := normalElementKey(key)

	var found []*parser.Assignment

	for i := range as {
		a := &as[i]
		if a.Op != parser.AssignSet || a.Line >= int(line) || inFunc && a.Line < scope.Start {
			continue
		}

		b, k, ok := splitElement(a.Target)
		if !ok || !strings.EqualFold(b, base) || normalElementKey(k) != want || !sameScope(a.Line) {
			continue
		}

		found = append(found, a)
	}

	if len(found) == 0 {
		return nil
	}

	slices.SortFunc(found, func(x, y *parser.Assignment) int { return x.At - y.At })

	// What the key reads, and the base itself, must hold at the call what
	// they held at the last write.
	last := found[len(found)-1]
	names := keyNames(key)

	for i := range as {
		a := &as[i]
		if a.At <= last.At || a.Line >= int(line) || a.Op == parser.AssignAttribute {
			continue
		}

		target := stripLocalScope(strings.TrimSpace(a.Target))
		if strings.EqualFold(target, stripLocalScope(base)) || lex.ContainsFold(names, target) {
			return nil
		}
	}

	return found
}

// stripLocalScope is name without a local., var-scoped or arguments. prefix,
// the forms a key's name is written to.
func stripLocalScope(name string) string {
	for _, scope := range []string{"local.", "arguments.", "variables."} {
		if len(name) > len(scope) && strings.EqualFold(name[:len(scope)], scope) {
			return name[len(scope):]
		}
	}

	return name
}

// keyNames are the names a key expression reads, outside its quoted strings:
// `ARGUMENTS.runName` is runName, `"a" & i` is i. A dotted name is reduced to
// what follows a scope (stripLocalScope).
func keyNames(key string) []string {
	var names []string

	for i := 0; i < len(key); {
		switch b := key[i]; {
		case b == '"' || b == '\'':
			end := strings.IndexByte(key[i+1:], b)
			if end < 0 {
				return names
			}

			i += end + 2
		case lex.IsWordStart(b):
			j := i
			for j < len(key) && (lex.IsWord(key[j]) || key[j] == '.') {
				j++
			}

			names = append(names, stripLocalScope(key[i:j]))
			i = j
		default:
			i++
		}
	}

	return names
}

// normalElementKey is a key's text compared without case and without the
// space outside its quoted strings.
func normalElementKey(key string) string {
	var b strings.Builder

	var quote byte

	for i := range len(key) {
		c := key[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			continue
		}

		b.WriteByte(c)
	}

	return strings.ToLower(b.String())
}

// splitElement splits `base[ key ]` into its base, a dotted name, and its key's
// text: one index, closing the expression, holding something.
func splitElement(s string) (base, key string, ok bool) {
	s = strings.TrimSpace(s)

	open := strings.IndexByte(s, '[')
	if open <= 0 || !strings.HasSuffix(s, "]") {
		return "", "", false
	}

	base = strings.TrimSpace(s[:open])
	if !isElementBase(base) {
		return "", "", false
	}

	if closeAt := closingBracket(s, open); closeAt != len(s)-1 {
		return "", "", false
	}

	key = strings.TrimSpace(s[open+1 : len(s)-1])
	if key == "" {
		return "", "", false
	}

	return base, key, true
}

// closingBracket is the index of the ] that closes the [ at open in s, quoted
// strings stepped over, or -1.
func closingBracket(s string, open int) int {
	depth := 0

	for i := open; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			end := strings.IndexByte(s[i+1:], s[i])
			if end < 0 {
				return -1
			}

			i += end + 1
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

// elementReceiver is the base and key text of an element receiver. A tag's
// expression keeps the key in the variable (`run[runName]`); script spells it
// off (`pages[]`), so it is read back from the source in front of the call.
func elementReceiver(variable, content string, call *parser.CallSite) (base, key string, ok bool) {
	if base, key, ok = splitElement(variable); ok {
		return base, key, true
	}

	base, found := strings.CutSuffix(strings.TrimSpace(variable), "[]")
	if !found || !isElementBase(base) || call == nil || !call.HasSpan {
		return "", "", false
	}

	return elementBefore(content, base, int(call.StartByte))
}

// maxElementSpan bounds how far before a call its receiver's element read is
// looked for.
const maxElementSpan = 1024

// elementBefore finds `base[ key ]` closing just before the `.` of the method
// whose name starts at offset end in content.
func elementBefore(content, base string, end int) (elemBase, key string, ok bool) {
	if end <= 0 || end > len(content) {
		return "", "", false
	}

	j := end - 1
	for j >= 0 && isSpaceByte(content[j]) {
		j--
	}

	if j < 0 || content[j] != '.' {
		return "", "", false
	}

	j--
	for j >= 0 && isSpaceByte(content[j]) {
		j--
	}

	if j < 0 || content[j] != ']' {
		return "", "", false
	}

	closeAt := j

	// The nearest `base[` before it whose index closes there.
	for k := closeAt - 1; k >= 0 && closeAt-k <= maxElementSpan; k-- {
		if content[k] != '[' {
			continue
		}

		b := k - 1
		for b >= 0 && isSpaceByte(content[b]) {
			b--
		}

		start := b + 1 - len(base)
		if start < 0 || !strings.EqualFold(content[start:b+1], base) {
			continue
		}

		if start > 0 && (lex.IsWord(content[start-1]) || content[start-1] == '.') {
			continue
		}

		if closingBracket(content, k) != closeAt {
			continue
		}

		key = strings.TrimSpace(content[k+1 : closeAt])
		if key == "" {
			return "", "", false
		}

		return content[start : b+1], key, true
	}

	return "", "", false
}

func isSpaceByte(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' }

// isElementBase reports whether s names what an element is read from: a
// name, or a dotted one.
func isElementBase(s string) bool { return isIdent(s) || isDottedName(s) }
