package lint

import (
	"fmt"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerSecurityGapRules(DefaultRegistry)
}

func registerSecurityGapRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "HARDCODED_PERMISSION",
		DefaultSeverity: "WARNING",
		Check:           checkHardcodedPermission,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "SECRET_IN_FORM_VALUE",
		DefaultSeverity: "WARNING",
		Check:           checkSecretInFormValue,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "WINDOW_OPEN_NO_NOOPENER",
		DefaultSeverity: "WARNING",
		Check:           checkWindowOpenNoNoopener,
		OptIn:           true,
	})
}

// ---------------------------------------------------------------------------
// Shared non-CFML / custom tag scanner (HTML & custom `<prefix:tag ...>`)
// ---------------------------------------------------------------------------

type markupTag struct {
	name  string // lowercased tag name (e.g. "input", "ui:page", "script")
	start int    // byte offset of '<' in full source
	end   int    // byte offset after '>' in full source
	close bool
	body  string // attribute slice between tag name and '>' / '/>'
}

// scanMarkupTags scans opening and closing markup tags (HTML or custom tags
// like `<ui:page ...>`) across non-script regions of fc, skipping CFML comments
// (`<!--- ... --->`) and HTML comments (`<!-- ... -->`).
func scanMarkupTags(fc *FileContext, want func(lowerName string) bool) []markupTag {
	var out []markupTag

	for _, reg := range fc.Regions() {
		if reg.Kind == parser.RegionScript {
			continue
		}

		scanMarkupTagsInChunk(reg.Text, reg.Offset, want, &out, markupChunk)
	}

	return out
}

// chunkKind says what a chunk handed to scanMarkupTagsInChunk is.
type chunkKind uint8

const (
	// markupChunk is a page's own markup.
	markupChunk chunkKind = iota
	// scriptBodyChunk is a whole <script> or <style> body, where a `<` glued to
	// a name or `)` is a comparison.
	scriptBodyChunk
	// scriptStringChunk is the text of one string literal in such a body.
	scriptStringChunk
)

// scanMarkupTagsInChunk appends the tags in chunk. A `<script>` or `<style>`
// written in a script body is data, and reporting it would disturb the pairing
// of the real ones.
func scanMarkupTagsInChunk(chunk string, base int, want func(string) bool, out *[]markupTag, kind chunkKind) {
	unclosed := map[string]bool{}

	var tags tagReader

	n := len(chunk)
	i := 0

	var inString []bool
	if kind == scriptBodyChunk {
		inString = jsStringBytes(chunk)
	}

	for i < n {
		lt := strings.IndexByte(chunk[i:], '<')
		if lt < 0 {
			return
		}

		i += lt

		// Skip CFML comments `<!--- ... --->`.
		if strings.HasPrefix(chunk[i:], "<!---") {
			i = parser.SkipCFMLComment(chunk, i)

			continue
		}

		// Skip HTML comments `<!-- ... -->`.
		if strings.HasPrefix(chunk[i:], "<!--") {
			if end := strings.Index(chunk[i+4:], "-->"); end >= 0 {
				i += 4 + end + 3

				continue
			}

			return
		}

		name, nameEnd, closing, ok := markupTagName(chunk, i)
		if !ok {
			i++

			continue
		}

		rawText := name == "script" || name == "style"

		if kind == scriptBodyChunk && !closing && i > 0 && !inString[i] && !isCFMLTagAt(chunk, nameEnd, name) &&
			(lex.IsIdent(chunk[i-1]) || chunk[i-1] == ')' || chunk[i-1] == ']') {
			i = nameEnd

			continue
		}

		endIdx := tags.end(chunk, nameEnd)
		if endIdx < 0 || (kind != markupChunk && rawText) {
			i = nameEnd

			continue
		}

		appendMarkupTag(out, want, name, chunk, base, i, nameEnd, endIdx, closing)

		i = endIdx + 1

		if rawText && !closing && chunk[endIdx-1] != '/' {
			i = scanRawTextBody(chunk, base, name, chunk[nameEnd:endIdx], i, want, out, unclosed)
		}
	}
}

// scanRawTextBody handles the body of the element just opened, starting at
// chunk[from:], and returns where to carry on. A JavaScript or CSS body is
// lexed on its own, so nothing in it can run past the close tag. A template or
// JSON script is ordinary markup, as is what follows a missing close tag.
// unclosed records the elements with no close tag further on, so that each
// later opener does not search the rest of the chunk again.
func scanRawTextBody(chunk string, base int, name, attrs string, from int, want func(string) bool, out *[]markupTag, unclosed map[string]bool) int {
	if name == "script" {
		if typeAttr, ok := markupTagAttr(attrs, "type"); ok && !isJSScriptType(typeAttr) {
			return from
		}
	}

	if unclosed[name] {
		return from
	}

	closeIdx := parser.IndexFold(chunk[from:], "</"+name)
	if closeIdx < 0 {
		unclosed[name] = true

		return from
	}

	scanScriptBody(chunk[from:from+closeIdx], base+from, name == "script", want, out)

	return from + closeIdx
}

// A tag is read for its '>' only so far: without a bound a file of tags that
// never end, each of them read to the end of it, cost the square of its
// length. maxTagLength is the whole tag's, and maxTagSyntax that of the part
// outside quoted values and comments, which inline data leaves small. Once a
// scan has spent maxTagWaste on tags that never end, the rest of its tags are
// read no further than maxTagSyntax in all.
const (
	maxTagLength = 1 << 20
	maxTagSyntax = 16 << 10
	maxTagWaste  = 4 << 20
)

// findMarkupTagEnd is the offset of the '>' ending the tag whose attributes
// start at from, or -1 (parser.ReadMarkupTag).
func findMarkupTagEnd(s string, from int) int {
	var r tagReader

	return r.end(s, from)
}

// tagReader reads the ends of one text's tags, and remembers what it spent on
// those that never end.
type tagReader struct{ wasted int }

// end is findMarkupTagEnd for the next tag of the scan.
func (r *tagReader) end(s string, from int) int {
	whole := maxTagLength
	if r.wasted > maxTagWaste {
		whole = maxTagSyntax
	}

	s = s[:min(len(s), from+whole)]
	if from >= len(s) {
		return -1
	}

	// With no '>' near and no quoted value opening to carry the tag past here,
	// there is nothing to read for. A tag's first quote comes early.
	near := s[from:min(len(s), from+maxTagSyntax)]
	if strings.IndexByte(near, '>') < 0 {
		head := near[:min(len(near), 1<<10)]
		if len(near) == len(s)-from || strings.IndexByte(head, '"') < 0 && strings.IndexByte(head, '\'') < 0 {
			return -1
		}
	}

	end := parser.ReadMarkupTagWithin(s, from, maxTagSyntax)
	if end < 0 {
		r.wasted += len(s) - from
	}

	return end
}

// markupTagAttr is the value of attribute attrName (case-insensitive) in a
// markupTag's attribute body, the first when it is given twice.
func markupTagAttr(body, attrName string) (string, bool) {
	var (
		val   string
		found bool
	)

	parser.ReadMarkupTag(body, 0, func(a parser.MarkupAttr) {
		if !found && strings.EqualFold(a.Name, attrName) {
			val, found = body[a.ValStart:a.ValEnd], true
		}
	})

	return val, found
}

// ---------------------------------------------------------------------------
// 5. HARDCODED_PERMISSION (config-driven, OptIn)
// ---------------------------------------------------------------------------

type permAttrSpec struct {
	tagPattern string // lowercased exact tag name, "prefix:*", or "*"
	attrName   string // lowercased attribute name
}

func (p permAttrSpec) matchesTag(lowerTag string) bool {
	if p.tagPattern == "*" {
		return true
	}

	if prefix, ok := strings.CutSuffix(p.tagPattern, "*"); ok {
		return strings.HasPrefix(lowerTag, prefix)
	}

	return lowerTag == p.tagPattern
}

func configuredPermissionAttrs(fc *FileContext) []permAttrSpec {
	if fc.RC == nil {
		return nil
	}

	raw := fc.RC.ParamList("HardcodedPermissionChecker.attributes")
	if len(raw) == 0 {
		raw = fc.RC.ParamList("HARDCODED_PERMISSION.attributes")
	}

	if len(raw) == 0 {
		return nil
	}

	out := make([]permAttrSpec, 0, len(raw))

	for _, entry := range raw {
		tagPart, attrPart, ok := strings.Cut(strings.TrimSpace(entry), "@")
		if !ok {
			continue
		}

		tagPart = strings.ToLower(strings.TrimSpace(tagPart))
		attrPart = strings.ToLower(strings.TrimSpace(attrPart))

		if tagPart == "" || attrPart == "" {
			continue
		}

		out = append(out, permAttrSpec{tagPattern: tagPart, attrName: attrPart})
	}

	return out
}

type literalAssignState struct {
	hasLiteral    bool
	hasNonLiteral bool
}

func checkHardcodedPermission(fc *FileContext) []report.Issue {
	specs := configuredPermissionAttrs(fc)
	if len(specs) == 0 {
		return nil
	}

	pr := fc.ParseResult()
	if pr == nil {
		return nil
	}

	// Track whether each variable (keyed by funcScope + lowerVarName) is ever
	// assigned a non-literal value.
	states := collectLiteralOnlyVars(fc, pr)
	if len(states) == 0 {
		return nil
	}

	tags := scanMarkupTags(fc, func(lowerName string) bool {
		for _, sp := range specs {
			if sp.matchesTag(lowerName) {
				return true
			}
		}

		return false
	})

	var out []report.Issue

	for i := range tags {
		t := &tags[i]
		if t.close {
			continue
		}

		for _, sp := range specs {
			if !sp.matchesTag(t.name) {
				continue
			}

			val, ok := markupTagAttr(t.body, sp.attrName)
			if !ok {
				continue
			}

			varName := extractSingleInterpolatedVar(val)
			if varName == "" {
				continue
			}

			useLine := fc.LineTable().LineOf(t.start)
			fnName := strings.ToLower(pr.FuncScopeAt(useLine).Name)

			if isLiteralOnlyVar(states, fnName, varName) {
				msg := fmt.Sprintf("Review hardcoded permission: variable %q is assigned only literal values and passed to <%s %s=\"...\">.", varName, t.name, sp.attrName)
				out = append(out, fc.IssueAt(t.start, msg, varName))
			}
		}
	}

	return out
}

func collectLiteralOnlyVars(fc *FileContext, pr *parser.ParseResult) map[string]literalAssignState {
	states := map[string]literalAssignState{}

	assigns := pr.Assignments()
	for i := range assigns {
		a := &assigns[i]

		varName := normalizeTaintVarName(a.Target)
		if varName == "" {
			continue
		}

		fnName := strings.ToLower(pr.FuncScopeAt(a.Line).Name)
		key := fnName + "\x00" + varName
		st := states[key]

		if a.Op == parser.AssignSet && isSimpleLiteralRHS(valueText(a.ValueText(pr.Content))) {
			st.hasLiteral = true
		} else {
			st.hasNonLiteral = true
		}

		states[key] = st
	}

	// Tag output bindings (<cfquery name>, <cfinvoke returnvariable>, etc.) are non-literal writes.
	for _, tag := range fc.Tags() {
		if tag.Close {
			continue
		}

		attrs := scriptTagOutputAttrs[tag.Name]
		if len(attrs) == 0 {
			continue
		}

		fnName := strings.ToLower(pr.FuncScopeAt(fc.LineTable().LineOf(tag.Start)).Name)

		for attr := range attrs {
			if val, ok := tag.Attr(attr); ok {
				if varName := normalizeTaintVarName(val); varName != "" {
					key := fnName + "\x00" + varName
					st := states[key]
					st.hasNonLiteral = true
					states[key] = st
				}
			}
		}
	}

	return states
}

func isLiteralOnlyVar(states map[string]literalAssignState, fnName, rawVar string) bool {
	varName := normalizeTaintVarName(rawVar)
	if varName == "" {
		return false
	}

	if st, ok := states[fnName+"\x00"+varName]; ok {
		return st.hasLiteral && !st.hasNonLiteral
	}

	if fnName != "" {
		if st, ok := states["\x00"+varName]; ok {
			return st.hasLiteral && !st.hasNonLiteral
		}
	}

	return false
}

func isSimpleLiteralRHS(rhs string) bool {
	s := strings.TrimSpace(rhs)
	if s == "" {
		return false
	}

	if lit, ok := unquoteSimpleLiteral(s); ok {
		return !strings.Contains(lit, "#")
	}

	// A value may run to the end of a broken file, so it is not copied to lower it.
	if strings.EqualFold(s, "true") || strings.EqualFold(s, "false") {
		return true
	}

	// Numeric literal.
	hasDigit := false

	for i := range len(s) {
		c := s[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
		} else if c != '.' && (i != 0 || (c != '-' && c != '+')) {
			return false
		}
	}

	return hasDigit
}

// extractSingleInterpolatedVar extracts `perms` from `#perms#` or `#variables.perms#`,
// returning "" if val is not a single `#ident#` interpolation.
func extractSingleInterpolatedVar(val string) string {
	s := strings.TrimSpace(val)
	if len(s) < 3 || s[0] != '#' || s[len(s)-1] != '#' {
		return ""
	}

	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" || strings.Contains(inner, "#") {
		return ""
	}

	if normalizeTaintVarName(inner) == "" {
		return ""
	}

	return inner
}

// ---------------------------------------------------------------------------
// 3. SECRET_IN_FORM_VALUE (OptIn)
// ---------------------------------------------------------------------------

var csrfTokenHints = []string{"csrf", "xsrf", "antiforgery", "forgery", "requestverification", "nonce"}

func checkSecretInFormValue(fc *FileContext) []report.Issue {
	tags := scanMarkupTags(fc, func(lowerName string) bool {
		return lowerName == "input" || lowerName == "cfinput"
	})
	if len(tags) == 0 {
		return nil
	}

	var out []report.Issue

	for i := range tags {
		t := &tags[i]
		if t.close {
			continue
		}

		val, hasVal := markupTagAttr(t.body, "value")
		if !hasVal {
			continue
		}

		exprs := extractHashExprs(val)
		if len(exprs) == 0 {
			continue
		}

		inputType, _ := markupTagAttr(t.body, "type")
		inputType = strings.ToLower(strings.TrimSpace(inputType))

		if inputType == "" {
			inputType = "text"
		}

		if inputType == "password" {
			iss := fc.IssueAt(t.start,
				"Avoid pre-populating <input type=\"password\"> with a dynamic value; password values rendered into HTML expose secrets in page source.",
				"password")
			iss.Severity = "WARNING"
			out = append(out, iss)

			continue
		}

		if inputType != "hidden" && inputType != "text" {
			continue
		}

		nameAttr, _ := markupTagAttr(t.body, "name")
		idAttr, _ := markupTagAttr(t.body, "id")

		if isCSRFName(nameAttr) || isCSRFName(idAttr) {
			continue
		}

		if secretIdent := findSecretFormExprIdent(exprs); secretIdent != "" {
			msg := fmt.Sprintf("Potential secret rendered in <input type=%q value=\"...\"> (%s); avoid exposing secrets in HTML form values.", inputType, secretIdent)
			iss := fc.IssueAt(t.start, msg, secretIdent)
			iss.Severity = "INFO"
			out = append(out, iss)
		}
	}

	return out
}

// extractHashExprs returns the inner expressions of `#expr#` interpolations in
// val, skipping escaped `##` pairs.
func extractHashExprs(val string) []string {
	var out []string

	for i := 0; i < len(val); {
		if val[i] != '#' {
			i++

			continue
		}

		if i+1 < len(val) && val[i+1] == '#' {
			i += 2

			continue
		}

		end, _ := parser.HashExprEnd(val, i)
		if end < 0 {
			break
		}

		if expr := strings.TrimSpace(val[i+1 : end]); expr != "" {
			out = append(out, expr)
		}

		i = end + 1
	}

	return out
}

func isCSRFName(name string) bool {
	lower := strings.ToLower(name)
	for _, hint := range csrfTokenHints {
		if strings.Contains(lower, hint) {
			return true
		}
	}

	return false
}

func findSecretFormExprIdent(exprs []string) string {
	for _, expr := range exprs {
		for _, ident := range extractIdentRefs(expr) {
			if isCSRFName(ident) {
				continue
			}

			if looksLikeSecretName(ident) || strings.Contains(strings.ToLower(lastDottedSegment(ident)), "token") {
				return ident
			}
		}
	}

	return ""
}

func lastDottedSegment(s string) string {
	if _, after, ok := strings.CutLast(s, "."); ok {
		return after
	}

	return s
}

// ---------------------------------------------------------------------------
// 4. WINDOW_OPEN_NO_NOOPENER (OptIn)
// ---------------------------------------------------------------------------

func checkWindowOpenNoNoopener(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "window.open") < 0 {
		return nil
	}

	tags := scanMarkupTags(fc, func(lowerName string) bool {
		return lowerName == "script"
	})
	if len(tags) == 0 {
		return nil
	}

	var out []report.Issue

	for i := 0; i < len(tags); i++ {
		openTag := &tags[i]
		if openTag.close {
			continue
		}

		if _, hasSrc := markupTagAttr(openTag.body, "src"); hasSrc {
			continue
		}

		if typeAttr, hasType := markupTagAttr(openTag.body, "type"); hasType && !isJSScriptType(typeAttr) {
			continue
		}

		// Pair with the next closing </script>.
		bodyEnd := -1

		for j := i + 1; j < len(tags); j++ {
			if tags[j].close {
				bodyEnd = tags[j].start
				i = j

				break
			}
		}

		if bodyEnd <= openTag.end || bodyEnd > len(src) {
			continue
		}

		body := src[openTag.end:bodyEnd]
		if parser.IndexFold(body, "window.open") < 0 {
			continue
		}

		out = append(out, scanJSWindowOpen(fc, body, openTag.end)...)
	}

	return out
}

func isJSScriptType(t string) bool {
	s := strings.ToLower(strings.TrimSpace(t))
	if semi := strings.IndexByte(s, ';'); semi >= 0 {
		s = strings.TrimSpace(s[:semi])
	}

	// A type the server computes (`type="#scriptType#"`) is read as JavaScript,
	// which is what it almost always turns out to be, unless the part written
	// out cannot be part of one (`text/x-handlebars-#engine#`).
	if strings.ContainsAny(s, "#<") {
		return couldBeJSType(writtenPart(s))
	}

	switch s {
	case "", "text/javascript", "application/javascript", "application/ecmascript", "text/ecmascript", "module":
		return true
	default:
		return false
	}
}

// couldBeJSType reports whether written, the literal part of a computed script
// type, is compatible with a JavaScript one.
func couldBeJSType(written string) bool {
	written = strings.TrimSpace(written)
	if strings.Contains(written, "javascript") || strings.Contains(written, "ecmascript") {
		return true
	}

	for _, t := range []string{"text/javascript", "application/javascript", "module"} {
		if strings.HasPrefix(t, written) {
			return true
		}
	}

	return false
}

// writtenPart drops the tags and `#...#` expressions from an attribute value.
func writtenPart(s string) string {
	var b strings.Builder

	var until byte

	for i := range len(s) {
		switch c := s[i]; {
		case until != 0:
			if c == until {
				until = 0
			}
		case c == '<':
			until = '>'
		case c == '#':
			until = '#'
		default:
			b.WriteByte(c)
		}
	}

	return b.String()
}

func scanJSWindowOpen(fc *FileContext, body string, baseOffset int) []report.Issue {
	var out []report.Issue

	// Searched as code, so nothing in a comment or a string is taken for a
	// call or a bracket; argument values are read from body.
	code := jsCode(body)

	var closers map[int]int

	n := len(code)
	i := 0

	for i < n {
		if !lex.IsWordStart(code[i]) {
			i++

			continue
		}

		start := i
		for i < n && lex.IsIdent(code[i]) {
			i++
		}

		if code[start:i] != "window" {
			continue
		}

		if start > 0 && code[start-1] == '.' {
			continue
		}

		j := lex.SkipSpace(code, i)
		if j >= n || code[j] != '.' {
			continue
		}

		k := lex.SkipSpace(code, j+1)
		if !strings.HasPrefix(code[k:], "open") {
			continue
		}

		afterOpen := k + len("open")
		if afterOpen < n && lex.IsIdent(code[afterOpen]) {
			continue
		}

		parenIdx := lex.SkipSpace(code, afterOpen)
		if parenIdx >= n || code[parenIdx] != '(' {
			continue
		}

		if closers == nil {
			closers = matchParens(code)
		}

		closeIdx, ok := closers[parenIdx]
		if !ok {
			continue
		}

		argsText := code[parenIdx+1 : closeIdx]

		if jsReturnValueUsed(code, start, closeIdx) {
			i = closeIdx + 1

			continue
		}

		args := jsArgs(body[parenIdx+1:closeIdx], argsText)
		if len(args) == 0 || isSameOriginJSLiteral(args[0]) {
			i = closeIdx + 1

			continue
		}

		if len(args) >= 3 && hasNoopenerOrNoreferrer(args[2]) {
			i = closeIdx + 1

			continue
		}

		msg := "window.open() without \"noopener\" or \"noreferrer\" in windowFeatures allows reverse tabnabbing; add \"noopener,noreferrer\" when the opened window handle is not needed."
		out = append(out, fc.IssueAt(baseOffset+start, msg, "window.open"))
		i = closeIdx + 1
	}

	return out
}

// matchParens pairs each parenthesis of code (jsCode) with the one closing it,
// in one pass: looking forward from each cost the square of the length where
// none closed.
func matchParens(code string) map[int]int {
	closers := map[int]int{}

	var open []int

	for i := range len(code) {
		switch code[i] {
		case '(':
			open = append(open, i)
		case ')':
			if n := len(open); n > 0 {
				closers[open[n-1]] = i
				open = open[:n-1]
			}
		}
	}

	return closers
}

// jsArgs splits a call's arguments where their code (jsCode) has its top-level
// commas, and returns them as written.
func jsArgs(written, code string) []string {
	parts := splitAtCommas(code)
	at := 0

	for i, p := range parts {
		parts[i] = written[at : at+len(p)]
		at += len(p) + 1
	}

	return parts
}

// jsReturnValueUsed reports whether the expression starting at start and ending
// at closeIdx has its return value consumed (assigned, returned, passed as an
// argument, chained with `.`, or tested in a condition).
func jsReturnValueUsed(body string, start, closeIdx int) bool {
	// Chained call/member: `window.open(...).focus()`.
	after := lex.SkipSpace(body, closeIdx+1)
	if after < len(body) && (body[after] == '.' || body[after] == '?') {
		return true
	}

	// Walk backward over whitespace to inspect the immediately preceding token.
	p := start - 1
	for p >= 0 && (body[p] == ' ' || body[p] == '\t' || body[p] == '\r' || body[p] == '\n') {
		p--
	}

	if p < 0 {
		return false
	}

	switch body[p] {
	case '=', '(', ',', '?', '!', '&', '|':
		return true
	case ':':
		// `case 1:` and `default:` labels end in a colon but consume nothing.
		return !isSwitchLabel(body, p)
	}

	// Check for `return window.open(...)`.
	if lex.IsIdent(body[p]) {
		end := p + 1
		for p >= 0 && lex.IsIdent(body[p]) {
			p--
		}

		if body[p+1:end] == "return" {
			return true
		}
	}

	return false
}

// isSwitchLabel reports whether the colon at body[colon] ends a `case X:` or
// `default:` label, judged from the statement text back to the previous
// `;`, `{` or `}`.
func isSwitchLabel(body string, colon int) bool {
	start := colon

	for start > 0 && body[start-1] != ';' && body[start-1] != '{' && body[start-1] != '}' {
		start--
	}

	// A statement needs no `;`: the label can be the last line alone (even when
	// an earlier semicolon-less `case` precedes it with a ternary expression).
	if at := start + strings.LastIndexByte(body[start:colon], '\n') + 1; at > start && labelText(body[at:colon]) {
		start = at
	}

	// `case 1: w = ok ? null : x` ends in a ternary's colon.
	if stmt := body[start:colon]; !labelText(stmt) || hasTernary(stmt) {
		return false
	}

	// An object-literal key named `default` looks the same; only a label sits
	// directly in a `switch (...) {` body.
	depth := 0

	for i := start - 1; i >= 0; i-- {
		switch body[i] {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				return braceOpensSwitch(body, i)
			}

			depth--
		}
	}

	return false
}

// labelText reports whether s is the text of a `case X` or `default` label.
func labelText(s string) bool {
	s = strings.TrimSpace(s)

	return strings.EqualFold(s, "default") ||
		len(s) > 4 && strings.EqualFold(s[:4], "case") && !lex.IsIdent(s[4])
}

// hasTernary reports whether a statement's code (jsCode) holds a ternary.
func hasTernary(stmt string) bool {
	for i := 0; i < len(stmt); i++ {
		if stmt[i] != '?' {
			continue
		}

		// `a?.b` and `a ?? b` are not ternaries.
		// `a?.5:b` is a ternary: `?.` chains only before a non-digit.
		chain := i+1 < len(stmt) && stmt[i+1] == '.' && (i+2 >= len(stmt) || stmt[i+2] < '0' || stmt[i+2] > '9')
		if chain || (i+1 < len(stmt) && stmt[i+1] == '?') {
			i++

			continue
		}

		return true
	}

	return false
}

// braceOpensSwitch reports whether the `{` at body[brace] follows `switch (...)`.
func braceOpensSwitch(body string, brace int) bool {
	j := brace - 1
	for j >= 0 && (body[j] == ' ' || body[j] == '\t' || body[j] == '\r' || body[j] == '\n') {
		j--
	}

	if j < 0 || body[j] != ')' {
		return false
	}

	depth := 0

	for ; j >= 0; j-- {
		switch body[j] {
		case ')':
			depth++
		case '(':
			depth--
		}

		if depth == 0 {
			break
		}
	}

	if j < 0 {
		return false
	}

	head := strings.TrimRight(body[:j], " \t\r\n")

	return len(head) >= 6 && strings.EqualFold(head[len(head)-6:], "switch") &&
		(len(head) == 6 || !lex.IsIdent(head[len(head)-7]))
}

// isSameOriginJSLiteral reports whether arg is a single quoted JS literal (or
// a string concatenation / template literal starting with a relative
// same-origin path prefix like `'reports/print.cfm?id=' + id`) that does not
// contain `#...#` CFML interpolation and cannot target an external origin.
func isSameOriginJSLiteral(arg string) bool {
	if lit, ok := unquoteSimpleLiteral(arg); ok {
		if strings.Contains(lit, "#") {
			return false
		}

		return isRelativeSameOriginPrefix(lit, false)
	}

	prefix, ok := leadingJSStringPrefix(arg)
	if !ok || prefix == "" || strings.Contains(prefix, "#") {
		return false
	}

	return isRelativeSameOriginPrefix(prefix, true)
}

func isRelativeSameOriginPrefix(lit string, requirePathHint bool) bool {
	low := strings.ToLower(strings.TrimSpace(lit))
	if strings.HasPrefix(low, "http://") ||
		strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "//") ||
		strings.HasPrefix(low, "javascript:") ||
		strings.HasPrefix(low, "data:") ||
		strings.Contains(low, "://") ||
		strings.HasSuffix(low, ":") {
		return false
	}

	// A backslash at the start is read as a slash by browsers (`/\evil.com`).
	if strings.HasPrefix(low, "\\") {
		return false
	}

	if requirePathHint {
		// The dynamic part follows the prefix, so a prefix that is only `/`
		// lets it start `/evil.com` and turn the URL protocol-relative: the
		// prefix must already name a path segment.
		if strings.HasPrefix(low, "/") && (len(low) < 2 || low[1] == '/' || low[1] == '\\') {
			return false
		}

		return strings.ContainsAny(low, "/?.")
	}

	return true
}

// leadingJSStringPrefix returns the static leading text of a JS string
// concatenation ('a/b?x=' + y) or template literal (`/a/b?x=${y}`).
func leadingJSStringPrefix(arg string) (string, bool) {
	s := strings.TrimSpace(arg)
	if len(s) < 2 {
		return "", false
	}

	q := s[0]
	if q != '\'' && q != '"' && q != '`' {
		return "", false
	}

	for i := 1; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++

			continue
		}

		if q == '`' && s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			return s[1:i], true
		}

		if s[i] == q {
			rest := strings.TrimSpace(s[i+1:])
			if rest == "" || strings.HasPrefix(rest, "+") {
				return s[1:i], true
			}

			return "", false
		}
	}

	return "", false
}

func hasNoopenerOrNoreferrer(featuresArg string) bool {
	low := strings.ToLower(featuresArg)

	return strings.Contains(low, "noopener") || strings.Contains(low, "noreferrer")
}
