package parser

import "strings"

// FindCallContext finds the function name being called at the cursor position
// and which parameter the cursor is on (0-based). Also returns the full qualifier.
func FindCallContext(content string, line, char int) (funcName string, qualifier string, activeParam int) {
	lineText := LineTextAt(content, line)
	if lineText == "" {
		return "", "", 0
	}

	pos := min(char, len(lineText))

	// Walk backwards from cursor to find the opening paren
	depth := 0
	commas := 0

	for i := pos - 1; i >= 0; i-- {
		switch lineText[i] {
		case ')':
			depth++
		case '(':
			if depth == 0 {
				// Found the opening paren — extract function name before it
				funcName, qualifier := calleeBefore(lineText, i)

				return funcName, qualifier, commas
			}

			depth--
		case ',':
			if depth == 0 {
				commas++
			}
		}
	}

	return "", "", 0
}

// calleeBefore splits the callee ending at the paren at end into its name and
// qualifier. A qualifier that is itself a call's result — `getService("x").`
// — is that call's text.
func calleeBefore(lineText string, end int) (funcName, qualifier string) {
	start := end - 1
	for start >= 0 && (isIdentPart(lineText[start]) || lineText[start] == '.') {
		start--
	}

	start++

	name := lineText[start:end]

	qual, funcN, ok := strings.CutLast(name, ".")
	if !ok {
		return name, ""
	}

	if qual == "" {
		return funcN, receiverText(strings.TrimRight(lineText[:start], " \t\r\n?"))
	}

	return funcN, qual
}

// receiverText is the call or the dotted name that ends text, which a dot
// follows, on the same line or a later one, or "~" when it is neither.
func receiverText(text string) string {
	end := len(text)
	if end == 0 {
		return "~"
	}

	start := end
	call := text[end-1] == ')'

	if call {
		start = matchingParenBack(text, end-1)
		if start < 0 {
			return "~"
		}
	}

	for start > 0 && (isIdentPart(text[start-1]) || !call && text[start-1] == '.') {
		start--
	}

	if start == end {
		return "~"
	}

	return text[start:end]
}

// matchingParenBack is where the parenthesis closed at text[at] opens, or -1.
func matchingParenBack(text string, at int) int {
	depth := 0

	for i := at; i >= 0; i-- {
		switch text[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

// LineTextAt returns the text of the given 0-based line.
func LineTextAt(content string, line int) string {
	offset := 0
	for range line {
		idx := strings.IndexByte(content[offset:], '\n')
		if idx < 0 {
			return ""
		}

		offset += idx + 1
	}

	end := strings.IndexByte(content[offset:], '\n')
	if end < 0 {
		return content[offset:]
	}

	return content[offset : offset+end]
}

// IsWordChar reports whether b is a valid identifier character.
func IsWordChar(b byte) bool {
	return isIdentPart(b)
}

// WordAtPosition returns the word at the given line/char position.
func WordAtPosition(content string, line, char int) string {
	lineText := LineTextAt(content, line)
	if lineText == "" && line > 0 {
		return ""
	}

	char = min(char, len(lineText))

	start := char
	for start > 0 && IsWordChar(lineText[start-1]) {
		start--
	}

	end := char
	for end < len(lineText) && IsWordChar(lineText[end]) {
		end++
	}

	if start == end {
		return ""
	}

	return lineText[start:end]
}

// QualifierBeforeWord returns the identifier before the dot preceding the word at cursor.
// Returns "~" prefix for createObject/new patterns, "~?" for call expressions, and
// a bare "~" for a receiver that cannot be read, such as one on the line before.
func QualifierBeforeWord(content string, line, char int) string {
	lineText := LineTextAt(content, line)
	if lineText == "" {
		return ""
	}

	start := min(char, len(lineText))
	for start > 0 && IsWordChar(lineText[start-1]) {
		start--
	}

	if start < 1 || lineText[start-1] != '.' {
		return ""
	}

	dotPos := start - 1
	if dotPos > 0 && lineText[dotPos-1] == '?' {
		dotPos-- // `user?.getName()`
	}

	if dotPos > 0 && lineText[dotPos-1] == ')' {
		return callResultQualifier(lineText, dotPos)
	}

	if dotPos > 0 && lineText[dotPos-1] == ']' {
		return "~"
	}

	end := dotPos

	s := end - 1
	for s >= 0 && IsWordChar(lineText[s]) {
		s--
	}

	s++
	if s == end {
		// A call chained on the line before, `.save()`, or on a string: there
		// is a receiver, which this line does not name.
		return "~"
	}

	qualifier := lineText[s:end]
	if strings.EqualFold(qualifier, "this") && strings.HasSuffix(strings.TrimRight(lineText[:s], " \t"), ".") {
		// Treat a member named this as an unresolved receiver.
		return "~"
	}

	return qualifier
}

// callResultQualifier is QualifierBeforeWord's answer when the dot at dotPos
// follows a closing paren: "~" and the component for a createObject(…) or a
// new X(), "~?" and the call's text for any other call, and a bare "~" when
// neither can be read.
func callResultQualifier(lineText string, dotPos int) string {
	prefix := lineText[:dotPos]
	lowerPrefix := strings.ToLower(prefix)

	if qualifier := createObjectQualifier(prefix); qualifier != "" {
		return qualifier
	}

	if idx := strings.LastIndex(lowerPrefix, "new "); idx >= 0 {
		rest := strings.TrimSpace(prefix[idx+4:])
		if parenIdx := strings.IndexByte(rest, '('); parenIdx >= 0 {
			rest = rest[:parenIdx]
		}

		rest = strings.Trim(rest, "\"'")
		if rest != "" {
			return "~" + rest
		}
	}

	depth := 0

	i := dotPos - 1
	for i >= 0 {
		if lineText[i] == ')' {
			depth++
		} else if lineText[i] == '(' {
			depth--
			if depth == 0 {
				break
			}
		}

		i--
	}

	if i > 0 {
		fnEnd := i

		fnStart := fnEnd - 1
		for fnStart >= 0 && IsWordChar(lineText[fnStart]) {
			fnStart--
		}

		fnStart++
		if fnStart < fnEnd {
			return "~?" + lineText[fnStart:dotPos]
		}
	}

	return "~"
}

// createObjectQualifier recognises a constructor immediately before the dot.
// The scanner identifies its parentheses without mistaking quoted text or
// a nested call for the receiver, and the expression parser reads its arguments.
func createObjectQualifier(prefix string) string {
	if IndexFold(prefix, "createObject") < 0 {
		return ""
	}

	sc := NewScanner(prefix)

	var (
		calls    []int
		previous Token
	)

	for tok := sc.NextSkipComments(); tok.Kind != TokEOF; tok = sc.NextSkipComments() {
		switch tok.Kind {
		case TokLParen:
			at := -1
			if previous.Kind == TokIdent && identEq(previous.Value, "createObject") {
				at = tok.Offset
			}

			calls = append(calls, at)
		case TokRParen:
			if len(calls) == 0 {
				break
			}

			at := calls[len(calls)-1]
			calls = calls[:len(calls)-1]

			if at >= 0 && tok.Offset == len(prefix)-1 {
				p := scriptParser{sc: NewScanner(prefix[at:]), baseOffset: -1}
				if target := p.readCreateObjectPath(); target != "" && target != "$any" {
					return "~" + target
				}

				return "~"
			}
		default:
		}

		previous = tok
	}

	return ""
}

// ComponentPathAtCursor checks if the cursor is on a component dot-path in a
// recognized context (new, createObject, extends, implements, type, returntype, etc).
func ComponentPathAtCursor(content string, line, char int) string {
	lineText := LineTextAt(content, line)
	if lineText == "" {
		return ""
	}

	pos := min(char, len(lineText))

	start := pos
	for start > 0 && (IsWordChar(lineText[start-1]) || lineText[start-1] == '.') {
		start--
	}

	end := pos
	for end < len(lineText) && (IsWordChar(lineText[end]) || lineText[end] == '.') {
		end++
	}

	if start == end {
		return ""
	}

	dotPath := lineText[start:end]
	hasDot := strings.ContainsRune(dotPath, '.')

	before := strings.TrimRight(lineText[:start], " \t")
	lowerBefore := strings.ToLower(before)

	if word, ok := strings.CutSuffix(lowerBefore, "new"); ok && !endsInName(word) {
		return dotPath
	}

	if start > 0 && (lineText[start-1] == '"' || lineText[start-1] == '\'') {
		if lowerBefore = JoinCalls(lowerBefore); strings.Contains(lowerBefore, "createobject(") {
			return dotPath
		}

		if strings.Contains(lowerBefore, "isinstanceof(") {
			return dotPath
		}

		if strings.HasSuffix(strings.TrimRight(lowerBefore, " \t\"'"), "import") {
			return dotPath
		}
	}

	attrPrefixes := []string{"extends=", "implements=", "type=", "returntype=", "component="}
	for _, prefix := range attrPrefixes {
		if idx := strings.LastIndex(lowerBefore, prefix); idx >= 0 {
			afterAttr := before[idx+len(prefix):]

			// Not contentType=bean.getType(), nor the call in type=bean.getType().
			if endsInName(before[:idx]) || afterAttr == "" && strings.HasPrefix(strings.TrimLeft(lineText[end:], " \t"), "(") {
				continue
			}

			trimmed := strings.TrimLeft(afterAttr, " \t\"'")
			if trimmed == "" {
				return dotPath
			}
		}
	}

	after := strings.TrimLeft(lineText[end:], " \t")
	if strings.HasPrefix(after, "::") && isIdentStart(dotPath[0]) &&
		!identEq(dotPath, "super") && !identEq(dotPath, "static") && !strings.HasSuffix(lowerBefore, "java:") {
		return dotPath
	}

	lowerAfter := strings.ToLower(after)
	if hasDot && (strings.HasPrefix(lowerAfter, "function") || strings.HasPrefix(lowerAfter, "function ")) {
		return dotPath
	}

	if hasDot && after != "" && IsWordChar(after[0]) {
		beforeTrimmed := strings.TrimRight(lineText[:start], " \t")
		if beforeTrimmed != "" {
			lastCh := beforeTrimmed[len(beforeTrimmed)-1]
			if lastCh == '(' || lastCh == ',' {
				return dotPath
			}

			if strings.HasSuffix(strings.ToLower(beforeTrimmed), "required") {
				return dotPath
			}
		}
	}

	return ""
}

// endsInName reports whether what follows text goes on with a name in it, or is
// a field of one.
func endsInName(text string) bool {
	return text != "" && (IsWordChar(text[len(text)-1]) || text[len(text)-1] == '.')
}

// CfInvokeComponentAtCursor returns the component path if the cursor is inside
// a <cfinvoke> tag's method attribute value.
func CfInvokeComponentAtCursor(content string, line, char int) string {
	tag, cursorInTag := EnclosingTagAt(content, line, char)
	if tag == "" || cursorInTag < 0 {
		return ""
	}

	lower := strings.ToLower(tag)
	if !strings.HasPrefix(lower, "<cfinvoke") {
		return ""
	}

	methodIdx := strings.Index(lower, "method=")
	if methodIdx < 0 {
		return ""
	}

	valStart := methodIdx + 7
	if valStart >= len(tag) {
		return ""
	}

	q := tag[valStart]
	if q != '"' && q != '\'' {
		return ""
	}

	closeQ := strings.IndexByte(tag[valStart+1:], q)
	if closeQ < 0 {
		return ""
	}

	if cursorInTag <= valStart || cursorInTag > valStart+1+closeQ {
		return ""
	}

	compIdx := strings.Index(lower, "component=")
	if compIdx < 0 {
		return ""
	}

	cs := compIdx + 10
	if cs >= len(tag) {
		return ""
	}

	cq := tag[cs]
	if cq != '"' && cq != '\'' {
		return ""
	}

	closeC := strings.IndexByte(tag[cs+1:], cq)
	if closeC < 0 {
		return ""
	}

	return tag[cs+1 : cs+1+closeC]
}

// EnclosingTagAt returns the full tag text and cursor position within it.
func EnclosingTagAt(content string, line, char int) (tag string, cursorOffset int) {
	offset := 0
	for range line {
		idx := strings.IndexByte(content[offset:], '\n')
		if idx < 0 {
			return "", -1
		}

		offset += idx + 1
	}

	offset += char
	if offset > len(content) {
		offset = len(content)
	}

	tagStart := strings.LastIndex(content[:offset], "<")
	if tagStart < 0 {
		return "", -1
	}

	tagEnd := strings.IndexByte(content[tagStart:], '>')
	if tagEnd < 0 {
		return content[tagStart:offset], offset - tagStart
	}

	tagEnd += tagStart + 1
	if offset > tagEnd {
		return "", -1
	}

	return content[tagStart:tagEnd], offset - tagStart
}

// FilePathAtCursor checks if the cursor is inside a file path attribute value.
func FilePathAtCursor(content string, line, char int) string {
	lineText := LineTextAt(content, line)
	if lineText == "" {
		return ""
	}

	pos := min(char, len(lineText))
	qStart := -1

	var quote byte

	for i := pos - 1; i >= 0; i-- {
		if lineText[i] == '"' || lineText[i] == '\'' {
			qStart = i
			quote = lineText[i]

			break
		}
	}

	if qStart < 0 {
		return ""
	}

	qEnd := -1

	for i := qStart + 1; i < len(lineText); i++ {
		if lineText[i] == quote {
			qEnd = i

			break
		}
	}

	if qEnd < 0 || pos <= qStart || pos > qEnd {
		return ""
	}

	// A `#…#` of the query string is an expression, "a.cfm?id=#url.id#".
	if _, query, ok := strings.Cut(lineText[qStart+1:pos], "?"); ok && strings.Count(query, "#")%2 == 1 {
		return ""
	}

	value := PagePath(lineText[qStart+1 : qEnd])
	before := strings.ToLower(strings.TrimRight(lineText[:qStart], " \t"))

	if attr, ok := strings.CutSuffix(before, "="); ok {
		attr = strings.TrimRight(attr, " \t")

		for _, name := range []string{"template", "href", "action"} {
			if strings.HasSuffix(attr, name) {
				return value
			}
		}

		if strings.HasSuffix(attr, "url") && strings.Contains(attr, "location") {
			return value
		}

		return ""
	}

	if call, ok := strings.CutSuffix(before, "("); ok {
		call = strings.TrimRight(call, " \t")
		if strings.HasSuffix(call, "expandpath") || strings.HasSuffix(call, "location") || strings.HasSuffix(call, "include") {
			return value
		}

		return ""
	}

	if strings.HasSuffix(before, "include") {
		return value
	}

	return ""
}

// ResolverArgAtCursor checks if the cursor is inside a string argument of a
// resolver-matched call (e.g. getService("UserService")). Returns the resolved
// component dot-path or empty string.
func ResolverArgAtCursor(content string, line, char int, resolvers []Resolver) string {
	if len(resolvers) == 0 {
		return ""
	}

	lineText := LineTextAt(content, line)
	if lineText == "" {
		return ""
	}

	pos := min(char, len(lineText))
	qStart := -1

	var quote byte

	for i := pos - 1; i >= 0; i-- {
		if lineText[i] == '"' || lineText[i] == '\'' {
			qStart = i
			quote = lineText[i]

			break
		}
	}

	if qStart < 0 {
		return ""
	}

	qEnd := -1

	for i := qStart + 1; i < len(lineText); i++ {
		if lineText[i] == quote {
			qEnd = i

			break
		}
	}

	if qEnd < 0 || pos <= qStart || pos > qEnd {
		return ""
	}

	parenIdx := -1

	for i := qStart - 1; i >= 0; i-- {
		if lineText[i] == '(' {
			parenIdx = i

			break
		}
	}

	if parenIdx < 0 {
		return ""
	}

	funcEnd := parenIdx

	funcStart := funcEnd
	for funcStart > 0 && IsWordChar(lineText[funcStart-1]) {
		funcStart--
	}

	if funcStart == funcEnd {
		return ""
	}

	value := lineText[qStart+1 : qEnd]
	callExpr := lineText[funcStart:funcEnd] + "(\"" + value + "\")"

	return ResolveFromCall(callExpr, resolvers)
}
