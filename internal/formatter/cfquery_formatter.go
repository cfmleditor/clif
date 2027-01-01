package formatter

// cfquery_formatter.go — pretty-printer for the cfquery sub-grammar.

import (
	"bytes"
	"strings"
	"unicode/utf8"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/cfmleditor/clif/internal/lex"
)

// sqlClauseKeywords are SQL keywords that start a new clause and should begin
// on their own line.
var sqlClauseKeywords = map[string]bool{
	"SELECT": true, "FROM": true, "WHERE": true,
	"JOIN":  true,
	"ORDER": true, "GROUP": true, "HAVING": true,
	"INSERT": true, "UPDATE": true, "DELETE": true,
	"SET": true, "VALUES": true, "INTO": true,
	"UNION": true, "EXCEPT": true, "INTERSECT": true,
	"AND": true, "OR": true,
	"LIMIT": true, "OFFSET": true,
}

// sqlJoinModifiers are keywords that precede JOIN and should be kept on the same line.
var sqlJoinModifiers = map[string]bool{
	"INNER": true, "LEFT": true, "RIGHT": true, "OUTER": true, "CROSS": true,
}

// sqlKeywords are SQL keywords that should be uppercased but do not start a new line.
var sqlKeywords = map[string]bool{
	"AS": true, "ON": true,
}

// formatCFQuery pretty-prints a <cfquery>…</cfquery> block by re-parsing
// the content with the CFQuery sub-grammar.
// touchesPrevSibling reports whether n starts where its previous sibling ends,
// so the two are written adjacent with no space between them.
func touchesPrevSibling(n *sitter.Node) bool {
	prev := n.PrevSibling()

	return prev != nil && prev.EndByte() == n.StartByte()
}

// joinsQueryToken reports whether n is written straight after another token that
// it is one with: a string with a doubled quote is two strings to the grammar,
// `N'x'` a name and a string, `seq_#id#` a name and an expression, `||` two
// operators. A space there changes the SQL.
func (f *Formatter) joinsQueryToken(n *sitter.Node) bool {
	at := int(n.StartByte())

	if at < len(f.src) && f.src[at] == '(' {
		return f.isQueryCall(at)
	}

	if at <= 0 || at >= len(f.src) {
		return false
	}

	return f.inQuerySymbol(at) || isQueryWord(f.src[at-1], ']') && isQueryWord(f.src[at], '[')
}

// inQuerySymbol reports whether at is inside an operator of several characters
// the grammar reads as several: `||`, `->>`, `@>`.
func (f *Formatter) inQuerySymbol(at int) bool {
	if at+1 < len(f.src) && f.src[at] == '<' && lex.IsWordStart(f.src[at+1]) {
		return false // a tag: `=<cfqueryparam …>`
	}

	return at > 0 && at < len(f.src) &&
		strings.IndexByte("><=|&~*!-@:", f.src[at-1]) >= 0 && strings.IndexByte("><=|&~!*", f.src[at]) >= 0
}

// writeQueryOp writes the operator between two operands, spaced on each side
// unless it is part of a longer one there.
func (f *Formatter) writeQueryOp(op *sitter.Node) {
	if !f.inQuerySymbol(int(op.StartByte())) {
		f.write(" ")
	}

	f.write(f.text(op))

	if !f.inQuerySymbol(int(op.EndByte())) {
		f.write(" ")
	}
}

// sqlBeforeParen are the words that are no function's name before a `(`.
var sqlBeforeParen = map[string]bool{
	"ALL": true, "AND": true, "ANY": true, "AS": true, "BETWEEN": true, "BY": true, "CASE": true, "CHECK": true,
	"DEFAULT": true, "DISTINCT": true, "ELSE": true, "EXCEPT": true, "FROM": true, "HAVING": true, "IN": true,
	"INTERSECT": true, "INTO": true, "IS": true, "JOIN": true, "KEY": true, "LIKE": true, "LIMIT": true, "NOT": true,
	"ON": true, "OR": true, "OVER": true, "SELECT": true, "SET": true, "SOME": true, "THEN": true, "TOP": true,
	"UNION": true, "USING": true, "VALUES": true, "WHEN": true, "WHERE": true, "WITH": true,
}

// sqlBeforeTable are the words a table's name follows, whose `(` opens a list
// of columns.
var sqlBeforeTable = map[string]bool{
	"INTO": true, "UPDATE": true, "TABLE": true, "ON": true, "REFERENCES": true, "VIEW": true, "FROM": true, "JOIN": true,
}

// isQueryCall reports whether the `(` at is written straight after a function's
// name: `now()`, `left(a, 2)`. No space goes between, which MySQL refuses.
func (f *Formatter) isQueryCall(at int) bool {
	if at >= len(f.src) || f.src[at] != '(' {
		return false
	}

	if at > 0 && f.src[at-1] == '#' {
		return true // a name built with an expression: `#fn#(x)`
	}

	name, before := lastQueryWord(f.src[:at])
	if name == "" || sqlBeforeParen[name] {
		return false
	}

	word, _ := lastQueryWord(trimSpaceBytes(f.src[:before]))

	return !sqlBeforeTable[word]
}

// lastQueryWord is the word, in upper case, or dotted name that src ends in, and
// where it starts.
func lastQueryWord(src []byte) (string, int) {
	from := len(src)
	for from > 0 && (lex.IsWord(src[from-1]) || src[from-1] == '.') {
		from--
	}

	return strings.ToUpper(string(src[from:])), from
}

func isQueryWord(c, bracket byte) bool {
	return lex.IsWord(c) || c >= utf8.RuneSelf || c == bracket || strings.IndexByte("'\"`#@$", c) >= 0
}

// queryFunctionName is a function's name: one of SQL's own in lower case, any
// other as written, since names can be case-sensitive in the database.
func (f *Formatter) queryFunctionName(n *sitter.Node) string {
	if n.Kind() == "query_function_name" {
		return lowerText(f.text(n))
	}

	return f.text(n)
}

func (f *Formatter) formatCFQuery(n *sitter.Node) {
	attrs := f.collectAttrs(n)

	f.nl()
	f.writeIndent()
	f.write("<" + f.openTagNameOf("cfquery", n) + f.renderAttrs("cfquery", attrs) + ">\n")

	f.level++

	for i := range n.ChildCount() {
		c := n.Child(i)
		if c.Kind() == "cf_query_content" {
			querySrc := f.src[c.StartByte():c.EndByte()]
			if f.opts.QueryFormat && f.opts.ParseQuery != nil {
				f.formatQueryContent(c, querySrc)
			} else {
				// Emit verbatim, trimmed
				trimmed := trimSpace(string(querySrc))
				if trimmed != "" {
					f.writeIndent()
					f.write(trimmed + "\n")
				}
			}
		}
	}

	f.level--
	f.writeIndent()
	f.write("</" + f.closeTagNameOf("cfquery", n) + ">\n")
}

// formatQueryChildren walks the CFQuery parse tree and emits formatted SQL.
func (f *Formatter) formatQueryChildren(root *sitter.Node) {
	first := true

	for i := range root.ChildCount() {
		c := root.Child(i)
		f.formatQueryNode(c, &first)
	}

	// Ensure trailing newline
	if !f.lastNL {
		f.write("\n")
	}
}

// formatQueryNode emits a single query grammar node, inserting newlines
// before SQL clause keywords.
func (f *Formatter) formatQueryNode(n *sitter.Node, first *bool) {
	if n == nil {
		return
	}

	kind := n.Kind()

	switch kind {
	case "query_keyword":
		f.formatQueryKeyword(n, first)

	case "query_identifier":
		f.formatQueryIdentifier(n, first)

	case "query_function_name":
		f.querySeparator(first)
		f.write(lowerText(f.text(n)))

	case "query_function":
		f.formatQueryFunction(n, first)

	case "query_math_expression", "query_comparison_expression":
		left := n.ChildByFieldName("left")
		op := n.ChildByFieldName("operator")
		right := n.ChildByFieldName("right")

		f.formatQueryNode(left, first)

		if op != nil {
			f.writeQueryOp(op)
		}

		f.emitQueryExtrasAndRight(n, right, first)

	case "query_comma":
		f.formatQueryComma(n, first)

	case "cf_selfclose_tag":
		f.formatQuerySelfCloseTag(n, first)

	case "query_assignment_expression":
		// e.g. active = 1 or id = <cfqueryparam ...>
		left := n.ChildByFieldName("left")
		right := n.ChildByFieldName("right")

		f.formatQueryNode(left, first)
		f.write(" = ")
		f.emitQueryExtrasAndRight(n, right, first)

	case "query_operator", "query_open_paren", "query_close_paren":
		if *first || !f.joinsQueryToken(n) {
			f.querySeparator(first)
		}

		f.write(f.text(n))

	case "query_alias":
		// e.g. u.name or table alias
		left := n.ChildByFieldName("left")
		right := n.ChildByFieldName("right")

		f.formatQueryNode(left, first)
		f.write(".")
		f.formatQueryNodeInline(right)

	case "cf_if_tag":
		f.formatQueryIfTag(n, first)

	case "cf_if_alt":
		f.formatQueryCFIfAlt(n)

		*first = true

	case "cf_tag":
		f.formatQueryCFTag(n)

		*first = true

	case "parenthesized_query_node":
		f.formatQueryParenthesized(n, first)

	case "cf_comment":
		if !f.lastNL {
			f.write("\n")
		}

		f.writeIndent()

		// Written as it was typed, which for a block of commented-out markup would leave
		// every line after the first where it was while the first moves.
		comment := trimSpace(f.text(n))
		if holdsCommentedMarkup(comment) {
			comment = f.rebaseComment(comment, f.sourceIndent(n))
		}

		f.write(comment)
		f.write("\n")

		*first = true

	case "comment":
		// A comment on a line of its own in the source stays on one.
		if prev := n.PrevSibling(); prev != nil && !*first && f.hasNewlineBetween(prev.EndByte(), n.StartByte()) {
			f.write("\n")

			*first = true
		}

		f.querySeparator(first)
		f.writeSQLComment(n)

		if f.sqlComment {
			f.write("\n")

			*first = true
		}

	default:
		// Other nodes: emit text inline
		text := trimSpace(f.text(n))
		if text != "" {
			if *first {
				f.writeIndent()

				*first = false
			} else if !touchesPrevSibling(n) && !f.joinsQueryToken(n) {
				f.write(" ")
			}

			f.write(text)
		}
	}
}

// querySeparator starts a query item: the indent for the first on a line,
// otherwise a space.
func (f *Formatter) querySeparator(first *bool) {
	if *first {
		f.writeIndent()

		*first = false
	} else {
		f.write(" ")
	}
}

// formatQueryIfTag formats a <cfif> inside a query.
func (f *Formatter) formatQueryIfTag(n *sitter.Node, first *bool) {
	// If cfif is on the same source line as its prev sibling (no newline
	// in between), emit inline to preserve constructs like:
	// FROM <cfif cond>table_a<cfelse>table_b</cfif> alias
	if prev := n.PrevSibling(); prev != nil && !*first && !f.hasNewlineBetween(prev.EndByte(), n.StartByte()) {
		f.formatQueryCFIfInline(n)
	} else {
		f.formatQueryCFIf(n)

		*first = true
	}
}

// formatQueryKeyword formats a query_keyword inside a query.
func (f *Formatter) formatQueryKeyword(n *sitter.Node, first *bool) {
	text := f.text(n)
	upper := strings.ToUpper(text)

	out := upper
	if !f.opts.QueryUppercaseKeywords {
		out = text
	}

	switch {
	case sqlClauseKeywords[upper]:
		// JOIN stays on the same line if preceded by a join modifier
		prevIsJoinMod := false

		if upper == "JOIN" {
			if prev := n.PrevSibling(); prev != nil {
				prevText := strings.ToUpper(trimSpace(f.text(prev)))
				prevIsJoinMod = sqlJoinModifiers[prevText]
			}
		}

		if prevIsJoinMod {
			f.write(" " + out)
		} else {
			if !*first {
				f.write("\n")
			}

			f.writeIndent()
			f.write(out)
		}

		*first = false
	case sqlJoinModifiers[upper] && !f.isQueryCall(int(n.EndByte())):
		// Stay on same line if preceded by another join modifier (e.g. LEFT OUTER)
		prevIsJoinMod := false

		if prev := n.PrevSibling(); prev != nil {
			prevText := strings.ToUpper(trimSpace(f.text(prev)))
			prevIsJoinMod = sqlJoinModifiers[prevText]
		}

		if prevIsJoinMod {
			f.write(" " + out)
		} else {
			if !*first {
				f.write("\n")
			}

			f.writeIndent()
			f.write(out)
		}

		*first = false
	case upper == "ON":
		// ON indents one level deeper than the JOIN
		if !*first {
			f.write("\n")
		}

		f.level++
		f.writeIndent()
		f.write(out)

		f.level--
		*first = false
	default:
		if *first {
			f.writeIndent()

			*first = false
		} else {
			f.write(" ")
		}

		f.write(out)
	}
}

func (f *Formatter) queryKeyword(text, upper string) string {
	if f.opts.QueryUppercaseKeywords {
		return upper
	}

	return text
}

func (f *Formatter) prevIsJoinModifier(n *sitter.Node) bool {
	prev := n.PrevSibling()
	if prev == nil {
		return false
	}

	return sqlJoinModifiers[strings.ToUpper(trimSpace(f.text(prev)))]
}

// formatQueryIdentifier formats a query_identifier inside a query.
func (f *Formatter) formatQueryIdentifier(n *sitter.Node, first *bool) {
	text := f.text(n)
	upper := strings.ToUpper(text)
	kw := f.queryKeyword(text, upper)

	switch {
	case sqlClauseKeywords[upper]:
		if upper == "JOIN" && f.prevIsJoinModifier(n) {
			f.write(" " + kw)
		} else {
			if !*first {
				f.write("\n")
			}

			f.writeIndent()
			f.write(kw)
		}

		*first = false
	case sqlJoinModifiers[upper] && !f.isQueryCall(int(n.EndByte())):
		if f.prevIsJoinModifier(n) {
			f.write(" " + kw)
		} else {
			if !*first {
				f.write("\n")
			}

			f.writeIndent()
			f.write(kw)
		}

		*first = false
	case upper == "ON":
		if !*first {
			f.write("\n")
		}

		f.level++
		f.writeIndent()
		f.write(kw)
		f.level--
		*first = false
	case sqlKeywords[upper]:
		if *first {
			f.writeIndent()

			*first = false
		} else {
			f.write(" ")
		}

		if f.opts.QueryUppercaseKeywords {
			f.write(upper)
		} else {
			f.write(text)
		}
	default:
		if *first {
			f.writeIndent()

			*first = false
		} else if !touchesPrevSibling(n) && !f.joinsQueryToken(n) {
			f.write(" ")
		}

		f.write(text)
	}
}

// formatQueryFunction formats a query_function inside a query.
func (f *Formatter) formatQueryFunction(n *sitter.Node, first *bool) {
	// Handles both SQL functions (COUNT, UPPER) and table(columns), VALUES(...)
	nameNode := n.ChildByFieldName("name")
	argsNode := n.ChildByFieldName("arguments")

	// Determine name text and whether it's a keyword
	var nameText string

	isClauseKW := false

	if nameNode != nil {
		switch nameNode.Kind() {
		case "query_keyword":
			if f.opts.QueryUppercaseKeywords {
				nameText = strings.ToUpper(f.text(nameNode))
			} else {
				nameText = f.text(nameNode)
			}

			isClauseKW = sqlClauseKeywords[strings.ToUpper(f.text(nameNode))]
		case "query_function_name":
			nameText = lowerText(f.text(nameNode))
		default:
			nameText = f.text(nameNode)
		}
	}

	// Clause keywords (VALUES, SET) start a new line
	if isClauseKW {
		if !*first {
			f.write("\n")
		}

		f.writeIndent()
		f.write(nameText)

		*first = false
	} else {
		if *first {
			f.writeIndent()

			*first = false
		} else if !f.joinsQueryToken(n) {
			f.write(" ")
		}

		f.write(nameText)
	}

	// Emit arguments - use parenthesized handler for proper wrapping
	if argsNode != nil {
		// After INTO/UPDATE, name(cols) is a table — force space before (
		if !isClauseKW && nameNode != nil &&
			nameNode.Kind() != "query_keyword" && nameNode.Kind() != "query_function_name" &&
			nameNode.EndByte() == argsNode.StartByte() {
			if prev := n.PrevSibling(); prev != nil && prev.Kind() == "query_keyword" {
				prevText := strings.ToUpper(f.text(prev))
				if prevText == "INTO" || prevText == "UPDATE" {
					f.write(" ")
				}
			}
		}

		f.formatQueryParenthesized(argsNode, first)
	}
}

// formatQueryComma formats a query_comma inside a query.
func (f *Formatter) formatQueryComma(n *sitter.Node, first *bool) {
	switch {
	case f.opts.queryCommaPreserve():
		// Preserve: keep comma in its original position (leading or trailing)
		if *first {
			f.writeIndent()
			f.write(",")

			*first = false
		} else {
			f.write(",")

			nextIsTag := n.NextSibling() != nil && n.NextSibling().Kind() == "cf_selfclose_tag"
			if f.lineLen > f.opts.QueryLineWidth || nextIsTag {
				f.write("\n")

				*first = true
			}
		}
	case f.opts.queryCommaLeading():
		if *first {
			f.writeIndent()
			f.write(",")

			*first = false
		} else {
			nextIsTag := n.NextSibling() != nil && n.NextSibling().Kind() == "cf_selfclose_tag"
			if f.lineLen > f.opts.QueryLineWidth || nextIsTag {
				f.write("\n")
				f.writeIndent()
				f.write(",")
			} else {
				f.write(",")
			}

			*first = false
		}
	default:
		// Trailing comma mode ("after"). What it follows is on the line above
		// when that was a tag; a comma after a branch, a loop or a comment, or
		// one that begins a branch, stays where it is: it depends on them.
		if *first {
			if prev := n.PrevSibling(); prev != nil && !endsQueryLine(prev.Kind()) {
				f.appendTrailingComma()

				return
			}

			f.writeIndent()
			f.write(",")

			*first = false
		} else {
			nextIsTag := n.NextSibling() != nil && n.NextSibling().Kind() == "cf_selfclose_tag"
			if f.lineLen > f.opts.QueryLineWidth || nextIsTag {
				f.write(",\n")

				*first = true
			} else {
				f.write(",")

				*first = false
			}
		}
	}
}

// endsQueryLine reports whether a node of this kind in a query is one a comma
// cannot be moved up to.
func endsQueryLine(kind string) bool {
	switch kind {
	case "cf_if_tag", "cf_if_alt", "cf_tag", "cf_comment", "comment", "query_comment", "query_comma", "<cf", ">", "cf_start_tag", "cf_else_tag", "cf_elseif_tag":
		return true
	default:
		return false
	}
}

// formatQuerySelfCloseTag formats a cf_selfclose_tag inside a query.
func (f *Formatter) formatQuerySelfCloseTag(n *sitter.Node, first *bool) {
	// Embedded CF tag (e.g. <cfqueryparam ...>)
	if *first {
		f.writeIndent()

		*first = false
	} else {
		f.write(" ")
	}

	f.writeQuerySelfCloseTag(n)
	// Stay inline if followed by a non-clause keyword like AS
	if next := n.NextSibling(); next != nil &&
		(next.Kind() == "query_keyword" && !sqlClauseKeywords[strings.ToUpper(f.text(next))]) ||
		(next != nil && next.Kind() == "query_identifier" && sqlKeywords[strings.ToUpper(f.text(next))]) {
		*first = false
	} else {
		f.write("\n")

		*first = true
	}
}

// formatQueryCFIf handles <cfif>...</cfif> blocks inside cfquery.
func (f *Formatter) formatQueryCFIf(n *sitter.Node) {
	if !f.lastNL {
		f.write("\n")
	}

	var cond string

	phase := 0 // 0=before condition, 1=in condition, 2=body
	bodyFirst := true

	for i := range n.ChildCount() {
		c := n.Child(i)
		kind := c.Kind()

		if kind == "<cf" && phase == 0 {
			phase = 1

			continue
		}

		if kind == ">" && phase == 1 {
			f.writeIndent()
			f.write("<" + f.openTagNameOf("cfif", n) + " ")
			cond = f.normalizeCond(trimSpace(cond))
			f.write(cond + ">\n")

			f.level++
			phase = 2

			continue
		}

		if kind == "</cf" || (kind == ">" && phase == 2) {
			continue
		}

		if kind == "cf_if_alt" {
			if !f.lastNL {
				f.write("\n")
			}

			f.formatQueryCFIfAlt(c)

			continue
		}

		switch phase {
		case 1:
			cond += f.text(c)
		case 2:
			f.formatQueryNode(c, &bodyFirst)
		}
	}

	if !f.lastNL {
		f.write("\n")
	}

	f.level--
	f.writeIndent()
	f.write("</" + f.closeTagNameOf("cfif", n) + ">\n")
}

// formatQueryCFIfInline emits a cfif block inline (no newlines) when it is
// on the same source line as surrounding tokens (e.g. table name
// constructed via FROM <cfif>name_a<cfelse>name_b</cfif> alias).
func (f *Formatter) formatQueryCFIfInline(n *sitter.Node) {
	if !touchesPrevSibling(n) {
		f.write(" ")
	}

	f.write(trimSpace(f.text(n)))
}

// hasNewlineBetween checks if the source between two byte offsets contains a newline.
func (f *Formatter) hasNewlineBetween(start, end uint) bool {
	if start >= end {
		return false
	}

	for i := start; i < end; i++ {
		if f.src[i] == '\n' {
			return true
		}
	}

	return false
}

// formatQueryCFIfAlt handles <cfelse> and <cfelseif> inside cfquery.
func (f *Formatter) formatQueryCFIfAlt(n *sitter.Node) {
	f.level--

	tagEmitted := false
	bodyFirst := true

	for i := range n.ChildCount() {
		c := n.Child(i)
		switch c.Kind() {
		case "<cf":
			continue
		case "cf_else_tag":
			f.writeIndent()
			f.write("<" + f.openTagNameOf("cfelse", n) + ">\n")

			f.level++
			tagEmitted = true
		case "cf_elseif_tag":
			var cond string

			var condSb709 strings.Builder

			for j := range c.ChildCount() {
				ch := c.Child(j)
				if ch.Kind() != ">" {
					condSb709.WriteString(f.text(ch))
				}
			}

			cond += condSb709.String()

			cond = trimSpace(cond)
			if strings.HasPrefix(strings.ToLower(cond), "elseif") {
				cond = trimSpace(cond[6:])
			}

			f.writeIndent()
			f.write("<" + f.openTagNameOf("cfelseif", n) + " ")
			cond = f.normalizeCond(cond)
			f.write(cond + ">\n")

			f.level++
			tagEmitted = true
		case "cf_if_alt":
			if !f.lastNL {
				f.write("\n")
			}

			f.formatQueryCFIfAlt(c)
		default:
			if tagEmitted {
				f.formatQueryNode(c, &bodyFirst)
			}
		}
	}

	if !f.lastNL {
		f.write("\n")
	}
}

// formatQueryCFTag handles block CF tags like <cfloop>...</cfloop> inside cfquery.
func (f *Formatter) formatQueryCFTag(n *sitter.Node) {
	for i := range n.ChildCount() {
		if n.Child(i).Kind() == "cf_start_tag_with_selfclose" {
			f.formatCFSelfCloseAttrTag(n)

			return
		}
	}

	if !f.lastNL {
		f.write("\n")
	}

	name := f.tagName(n)
	attrs := f.collectAttrs(n)
	closed := f.hasRealCFEndTag(n)

	f.writeIndent()
	f.write("<" + f.openTagName(n) + f.renderAttrs(name, attrs) + ">\n")

	if closed {
		f.level++
	}

	// Emit body children (skip start/end tags)
	first := true

	for i := range n.ChildCount() {
		c := n.Child(i)
		switch c.Kind() {
		case "cf_start_tag", "cf_end_tag", "implicit_cf_end_tag":
			continue
		default:
			f.formatQueryNode(c, &first)
		}
	}

	if !f.lastNL {
		f.write("\n")
	}

	if closed {
		f.level--
		f.writeIndent()
		f.write("</" + f.closeTagName(n) + ">\n")
	}
}

// formatQueryParenthesized handles parenthesized expressions like VALUES (...).
func (f *Formatter) formatQueryParenthesized(n *sitter.Node, first *bool) {
	// Check if content has embedded CF tags (recursively)
	hasTag := f.queryNodeHasTag(n)

	// No space before or inside the paren of a function call.
	adjacentToPrev := f.isQueryCall(int(n.StartByte()))

	if *first {
		f.writeIndent()

		*first = false
	} else if !adjacentToPrev {
		f.write(" ")
	}

	switch {
	case isEmptyQueryParen(f.text(n)):
		f.write("()")
	case hasTag:
		// Complex parenthesized node with tags - emit with indentation
		f.writeParenWithTags(n)
	case f.queryFlat:
		f.writeParenInline(n, adjacentToPrev)
	case f.writeParenIfFits(n, adjacentToPrev):
	default:
		f.writeParenExpanded(n)
	}
}

// isEmptyQueryParen reports whether text is a single pair of parentheses
// containing only whitespace, without collapsing nested parens such as `(())`.
func isEmptyQueryParen(text string) bool {
	if len(text) < 2 || text[0] != '(' || text[len(text)-1] != ')' {
		return false
	}

	return trimSpace(text[1:len(text)-1]) == ""
}

// writeParenIfFits writes a parenthesized node on one line if it fits there,
// and otherwise writes nothing and reports false. What is measured is what is
// written: measured in the source, whose spacing differs, a node at the limit
// was laid out one way and the next format laid it out the other.
func (f *Formatter) writeParenIfFits(n *sitter.Node, adjacentToPrev bool) bool {
	// Writing drops no more than spaces, so most of what is too long is known
	// to be without writing it. That keeps deeply nested ones linear.
	room := f.opts.QueryLineWidth - f.lineLen

	for i := n.StartByte(); i < n.EndByte() && room >= 0; i++ {
		if strings.IndexByte(" \t\r\n", f.src[i]) < 0 {
			room--
		}
	}

	if room < 0 {
		return false
	}

	saved := f.saveState()
	f.queryFlat = true
	f.writeParenInline(n, adjacentToPrev)
	f.queryFlat = false

	if f.lineLen <= f.opts.QueryLineWidth && bytes.IndexByte(f.out.Bytes()[saved.outLen:], '\n') < 0 {
		return true
	}

	f.restoreState(&saved)

	return false
}

// writeParenInline writes a parenthesized node that fits on the line.
func (f *Formatter) writeParenInline(n *sitter.Node, adjacentToPrev bool) {
	f.write("(")

	if !adjacentToPrev {
		f.write(" ")
	}

	firstInner := true

	for i := range n.ChildCount() {
		c := n.Child(i)
		switch c.Kind() {
		case "(", ")":
			continue
		case "query_comma":
			f.write(",")
		default:
			if !firstInner && !f.joinsQueryToken(c) {
				f.write(" ")
			}

			firstInner = false

			f.formatQueryNodeInline(c)
		}
	}

	if !adjacentToPrev {
		f.write(" ")
	}

	f.write(")")
}

// writeParenExpanded writes a parenthesized node too wide for the line,
// breaking after a comma once the line runs past the width.
func (f *Formatter) writeParenExpanded(n *sitter.Node) {
	f.write("(\n")

	f.level++
	firstInner := true

	for i := range n.ChildCount() {
		c := n.Child(i)
		switch c.Kind() {
		case "(", ")":
			continue
		case "query_comma":
			if f.writeParenComma() {
				firstInner = true
			}
		default:
			if firstInner {
				f.writeIndent()
			} else if !f.joinsQueryToken(c) {
				f.write(" ")
			}

			firstInner = false

			f.formatQueryNodeInline(c)
		}
	}

	f.write("\n")

	f.level--
	f.writeIndent()
	f.write(")")
}

// writeParenComma writes a comma in an expanded parenthesized node, and a line
// break beside it once the line is past the width. Reports whether it ended on
// a newline so the caller knows to indent the next item instead of writing a
// leading space.
func (f *Formatter) writeParenComma() bool {
	switch {
	case f.lineLen <= f.opts.QueryLineWidth:
		f.write(",")

		return false
	case f.opts.queryCommaLeading():
		f.write("\n")
		f.writeIndent()
		f.write(",")

		return false
	default:
		f.write(",\n")

		return true
	}
}

// writeParenWithTags writes a parenthesized node holding CF tags, one item
// per line.
func (f *Formatter) writeParenWithTags(n *sitter.Node) {
	f.write("(\n")

	f.level++
	innerFirst := true

	for i := range n.ChildCount() {
		c := n.Child(i)
		switch c.Kind() {
		case "(", ")":
			continue
		case "query_comma":
			if !f.lastNL {
				f.write("\n")
			}

			f.writeIndent()
			f.write(",")

			innerFirst = false
		default:
			f.formatQueryNode(c, &innerFirst)
		}
	}

	if !f.lastNL {
		f.write("\n")
	}

	f.level--
	f.writeIndent()
	f.write(")")
}

// formatQueryNodeInline emits a query node without leading space/newline logic.
func (f *Formatter) formatQueryNodeInline(n *sitter.Node) {
	if n == nil {
		return
	}

	switch n.Kind() {
	case "query_keyword":
		if f.opts.QueryUppercaseKeywords {
			f.write(strings.ToUpper(f.text(n)))
		} else {
			f.write(f.text(n))
		}
	case "query_identifier":
		text := f.text(n)

		upper := strings.ToUpper(text)
		if sqlClauseKeywords[upper] || sqlKeywords[upper] {
			if f.opts.QueryUppercaseKeywords {
				f.write(upper)
			} else {
				f.write(text)
			}
		} else {
			f.write(text)
		}
	case "query_function_name":
		f.write(lowerText(f.text(n)))
	case "query_function":
		nameNode := n.ChildByFieldName("name")
		argsNode := n.ChildByFieldName("arguments")

		if nameNode != nil {
			f.write(f.queryFunctionName(nameNode))
		}

		if argsNode != nil {
			f.write("(")

			firstInner := true

			for i := range argsNode.ChildCount() {
				c := argsNode.Child(i)
				switch c.Kind() {
				case "(", ")":
					continue
				case "query_comma":
					f.write(",")
				default:
					if !firstInner && !f.joinsQueryToken(c) {
						f.write(" ")
					}

					firstInner = false

					f.formatQueryNodeInline(c)
				}
			}

			f.write(")")
		}
	case "query_math_expression", "query_comparison_expression":
		f.formatQueryNodeInline(n.ChildByFieldName("left"))

		if op := n.ChildByFieldName("operator"); op != nil {
			f.writeQueryOp(op)
		}

		if f.writeOperandComments(n) {
			f.writeIndent()
		}

		f.formatQueryNodeInline(n.ChildByFieldName("right"))
	case "query_alias":
		left := n.ChildByFieldName("left")
		right := n.ChildByFieldName("right")

		f.formatQueryNodeInline(left)
		f.write(".")
		f.formatQueryNodeInline(right)
	case "query_assignment_expression":
		left := n.ChildByFieldName("left")
		right := n.ChildByFieldName("right")

		f.formatQueryNodeInline(left)
		f.write(" = ")

		if f.writeOperandComments(n) {
			f.writeIndent()
		}

		f.formatQueryNodeInline(right)
	case "query_operator":
		if !f.joinsQueryToken(n) {
			f.write(" ")
		}

		f.write(f.text(n))
	case "query_open_paren", "query_close_paren":
		if !f.joinsQueryToken(n) {
			f.write(" ")
		}

		f.write(f.text(n))
	case "cf_selfclose_tag":
		f.writeQuerySelfCloseTag(n)
	case "parenthesized_query_node":
		first := true
		f.formatQueryParenthesized(n, &first)
	case "comment":
		f.writeSQLComment(n)
	default:
		f.write(trimSpace(f.text(n)))
	}
}

// writeOperandComments writes the comments among an operator's operands, which
// are no field of n, before its right one. It reports whether that is left to
// begin a line.
func (f *Formatter) writeOperandComments(n *sitter.Node) bool {
	for i := range n.ChildCount() {
		c := n.Child(i)

		switch c.Kind() {
		case "comment":
			f.writeSQLComment(c)

			if f.sqlComment {
				f.write("\n")
			} else {
				f.write(" ")
			}
		case "cf_comment":
			if !f.lastNL {
				f.write("\n")
			}

			f.level++
			f.writeIndent()
			f.write(f.normalizeCFComment(trimSpace(f.text(c)), f.sourceIndent(c)))
			f.write("\n")

			f.level--
		}
	}

	return f.lastNL
}

// writeSQLComment writes a comment in SQL. A `--` one runs to the end of its
// line, so whatever is written next begins another (see write): joined to it,
// a column or a condition was commented out.
func (f *Formatter) writeSQLComment(n *sitter.Node) {
	text := trimSpace(f.text(n))
	f.write(text)

	f.sqlComment = strings.HasPrefix(text, "--")
}

// writeQuerySelfCloseTag renders a cf_selfclose_tag with normalised attributes,
// matching the CFML formatter's self-close style.
func (f *Formatter) writeQuerySelfCloseTag(n *sitter.Node) {
	name := f.tagName(n)
	attrs := f.collectAttrs(n)
	f.write("<" + f.openTagName(n) + f.renderAttrs(name, attrs) + f.selfCloseEnd(n))
}

// emitQueryExtrasAndRight emits any cf_comment extras in a node, then the
// right-hand field node. If comments are present, the right node is emitted
// on a new indented line; otherwise it's emitted inline.
func (f *Formatter) emitQueryExtrasAndRight(n *sitter.Node, right *sitter.Node, first *bool) {
	if f.writeOperandComments(n) {
		*first = true
		f.formatQueryNode(right, first)
	} else {
		f.formatQueryNodeInline(right)
	}

	if right != nil && right.Kind() == "cf_selfclose_tag" {
		f.write("\n")

		*first = true
	}
}

// queryNodeHasTag checks recursively if a node contains any CF tags or comments,
// memoizing per node ID for the current query tree so deeply nested
// parenthesized query expressions do not rescan subtrees quadratically.
func (f *Formatter) queryNodeHasTag(n *sitter.Node) bool {
	if n == nil {
		return false
	}

	if f.queryTagCache == nil {
		f.queryTagCache = make(map[uintptr]bool)
	}

	id := n.Id()
	if cached, ok := f.queryTagCache[id]; ok {
		return cached
	}

	found := false

	for i := range n.ChildCount() {
		c := n.Child(i)
		switch c.Kind() {
		case "cf_selfclose_tag", "cf_if_tag", "cf_tag", "comment":
			found = true
		default:
			if c.ChildCount() > 0 && f.queryNodeHasTag(c) {
				found = true
			}
		}

		if found {
			break
		}
	}

	f.queryTagCache[id] = found

	return found
}

// formatQueryContent lays out a query body parsed with the query grammar.
func (f *Formatter) formatQueryContent(c *sitter.Node, querySrc []byte) {
	tree := f.opts.ParseQuery(querySrc)
	if tree == nil {
		trimmed := trimSpace(string(querySrc))
		if trimmed != "" {
			f.writeIndent()
			f.write(trimmed + "\n")
		}

		return
	}

	defer tree.Close()

	if tree.RootNode().HasError() {
		f.recordParseError("cfquery", tree.RootNode(), querySrc, c.StartPosition().Row)

		// The result is refused whatever follows, and walking a tree of
		// errors can take seconds: it is one node with every token under it.
		return
	}

	if f.treeTooDeep("cfquery", tree.RootNode()) {
		return
	}

	prevCache := f.queryTagCache
	f.queryTagCache = nil

	defer func() { f.queryTagCache = prevCache }()

	origSrc := f.src
	f.src = querySrc
	f.formatQueryChildren(tree.RootNode())
	f.src = origSrc
}
