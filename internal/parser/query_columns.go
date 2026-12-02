package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// QueryColumns is the columns of the query variable name, as the last place
// before offset before that gives it one declares them: a <cfquery name="…">
// whose SELECT lists them, `name = queryNew( "a,b" )`, or
// `name = queryExecute( "SELECT a, b FROM t" )`. ok is false when no such
// declaration is found, or the one found cannot say (`SELECT *`, a list
// written with CF tags or `#…#`). A column the declaration names with an
// expression it cannot read, `count(*)` with no alias, is left out of a list
// that is otherwise known.
func QueryColumns(content, name string, before int) (columns []string, ok bool) {
	// Dot completion asks on every `.`: a file that declares no query cannot
	// have this one, and the tag search and tokenize below are passes over it.
	if !MayDeclareQueryNamed(content, unscoped(name)) {
		return nil, false
	}

	return DeclaredQueryColumns(content, name, before, nil)
}

// QueryScope limits where a query is looked for. A query is a variable of the
// function that declares it: the search is within the function around the
// cursor, or, outside every function, passes over them all. The text is the
// whole file either way, so it is read as the file is, script or tags.
type QueryScope struct {
	From, To int            // only declarations from From to To are read; To <= 0 is the end
	Skip     []FunctionSpan // declarations in these are not read
}

// DeclaredQueryColumns is QueryColumns without the test of MayDeclareQuery, for
// a caller that has made it, and within scope, nil for the whole text.
func DeclaredQueryColumns(content, name string, before int, scope *QueryScope) (columns []string, ok bool) {
	if name == "" {
		return nil, false
	}

	qualifier, variable, qualified := strings.Cut(name, ".")
	if qualified {
		name = variable
	}

	inSkip := scope.skips

	best := -1

	// depth is how many blocks are open at the token being read, braces and the
	// tags that hold a branch; a declaration made in a block that has closed by
	// the cursor happened only if the branch was taken: the columns are not
	// known. bestDepth is the depth of the declaration that is the latest, and
	// leastSince how shallow it has been since.
	depth, bestDepth, leastSince := 0, 0, 0

	consider := func(start int, cols []string, known bool) {
		if start < before && start > best {
			best, columns, ok = start, cols, known && len(cols) > 0
			bestDepth, leastSince = depth, depth
		}
	}

	// A scope within a script file is scanned as that range alone, read as the
	// file is, and its tokens are relative to base; any other text is scanned
	// whole, and its tags are searched.
	from, to := 0, len(content)
	if scope != nil && scope.To > 0 {
		from, to = scope.From, scope.To
	}

	script := isScriptFile(content)
	sc, base := sourceScannerRange(content, from, to, script)

	if !script {
		queryTagColumns(content, name, qualifier, qualified, inSkip, consider, func(d int) { depth = d })

		depth = 0
	}

	// read is the next token, with the two before it kept: a `.` before a
	// name, and what that `.` follows.
	var prev, owner Token

	var last Token

	inLabel := false // after `case x` or `default`, up to its statement

	read := func() Token {
		t := sc.NextSkipComments()
		prev, owner, last = last, prev, t

		switch {
		case t.Kind == TokIdent && (strings.EqualFold(t.Value, "case") || strings.EqualFold(t.Value, "default")):
			inLabel = true
		case t.Kind == TokSemicolon || t.Kind == TokLBrace || t.Kind == TokRBrace:
			inLabel = false
		}

		depth = max(depth+blockChange(t, prev, owner), 0)

		if best >= 0 && base+t.Offset < before && base+t.Offset > best {
			leastSince = min(leastSince, depth)
		}

		return t
	}

	for t := read(); t.Kind != TokEOF; t = read() {
		if t.Kind != TokIdent || !strings.EqualFold(t.Value, name) || inSkip(base+t.Offset) {
			continue
		}

		if !queryAssignmentScopeMatches(prev, owner, qualifier, qualified) {
			continue
		}

		// `for ( var users in rows )` binds the name to another value.
		next := sc.PeekSkipComments()
		if next.Kind == TokIdent && strings.EqualFold(next.Value, "in") {
			consider(base+t.Offset, nil, false)

			continue
		}

		if next.Kind != TokEquals {
			continue
		}

		if !assignsAt(prev, owner, inLabel) {
			continue
		}

		start := base + t.Offset

		eq := read() // =

		// `users == 1` compares, and `users => ...` is an arrow: neither sets it.
		if next := sc.PeekSkipComments(); (next.Kind == TokEquals || next.Kind == TokGT) && next.Offset == eq.Offset+1 {
			continue
		}

		// What the variable is set to, when it is not a query that can be
		// read: its earlier columns no longer hold.
		fn := read()
		if fn.Kind != TokIdent || sc.PeekSkipComments().Kind != TokLParen {
			consider(start, nil, false)

			continue
		}

		read() // (

		arg := read()
		if arg.Kind != TokString || len(arg.Value) < 2 {
			consider(start, nil, false)

			continue
		}

		// A string that goes on, `"SELECT id, " & cols & " FROM t"`, is the
		// front of one that is not known.
		if next := sc.PeekSkipComments(); next.Kind != TokComma && next.Kind != TokRParen {
			consider(start, nil, false)

			continue
		}

		text := arg.Value[1 : len(arg.Value)-1]

		switch {
		case strings.EqualFold(fn.Value, "queryNew"):
			// A list with a `#...#` is not the text it spells.
			consider(start, splitColumnList(text), !strings.Contains(text, "#"))
		case strings.EqualFold(fn.Value, "queryExecute"):
			cols, known := sqlSelectColumns(text)

			// An options argument that asks for an array or a struct returns no
			// query.
			if returnsNoQuery(callTail(content, base+sc.Pos())) {
				known = false
			}

			consider(start, cols, known)
		default:
			consider(start, nil, false)
		}
	}

	if ok && leastSince < bestDepth {
		return nil, false // a branch that was not certainly taken
	}

	return columns, ok
}

func queryAssignmentScopeMatches(prev, owner Token, qualifier string, qualified bool) bool {
	if !qualified {
		return true
	}

	if prev.Kind == TokDot {
		return strings.EqualFold(owner.Value, qualifier)
	}

	return strings.EqualFold(qualifier, "local")
}

// blockChange is how t changes the depth of blocks open: a brace, or the tag
// that opens or closes a branch (`<cfif>`, `</cfloop>`).
func blockChange(t, prev, owner Token) int {
	switch {
	case t.Kind == TokLBrace:
		return 1
	case t.Kind == TokRBrace:
		return -1
	case t.Kind != TokIdent || prev.Kind == TokDot:
		return 0
	}

	switch strings.ToLower(t.Value) {
	case "cfif", "cfloop", "cfswitch", "cftry", "cfcase", "cfdefaultcase", "cfcatch", "cffinally", "cfwhile":
	default:
		return 0
	}

	switch {
	case prev.Kind == TokLT:
		return 1
	case prev.Kind == TokSlash && owner.Kind == TokLT:
		return -1
	default:
		return 0
	}
}

// splitColumnList is the names in a queryNew column list, "id,name".
func splitColumnList(list string) []string {
	var out []string

	for part := range strings.SplitSeq(list, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}

	return out
}

// SQLSelectColumns returns the column names of sql's first top-level SELECT:
// the alias of each item, or the column's own name with its table dropped.
// known is false when the list cannot be read whole: `*`, `#…#`, a CF tag in
// the SELECT list, or no SELECT.
func SQLSelectColumns(sql string) (columns []string, known bool) {
	return sqlSelectColumns(sql)
}

// sqlSelectColumns is the names a SELECT's columns are given: the alias of
// each item, or the column's own name with its table dropped. known is false
// when the list cannot be read whole: `*`, or no SELECT.
func sqlSelectColumns(sql string) (columns []string, known bool) {
	sql = blankSQLComments(sql)

	from, to, found := selectListBounds(sql)
	if !found {
		return nil, false
	}

	// A list written with `#…#` or CF tags is not what its text says.
	if list := sql[from:to]; strings.Contains(list, "#") || strings.Contains(strings.ToLower(list), "<cf") || strings.Contains(strings.ToLower(list), "</cf") {
		return nil, false
	}

	for _, item := range splitSQLTopLevel(sql[from:to], ',') {
		item = strings.TrimSpace(item)

		switch {
		case item == "":
		case strings.HasSuffix(item, "*"):
			return nil, false
		default:
			if name := columnName(item); name != "" {
				columns = append(columns, name)
			}
		}
	}

	return columns, true
}

// selectListBounds is where the item list of the first top-level SELECT in sql
// stands: after the keyword and any DISTINCT, ALL or TOP n [PERCENT] [WITH TIES],
// up to its FROM at the statement's own level, or the end when there is none.
func selectListBounds(sql string) (from, to int, ok bool) {
	i := findTopLevelSQLWord(sql, "select")
	if i < 0 {
		return 0, 0, false
	}

	from = i + len("select")

	for {
		if j := sqlWordAt(sql, from, "distinct"); j >= 0 {
			from = j

			continue
		}

		if j := sqlWordAt(sql, from, "all"); j >= 0 {
			from = j

			continue
		}

		if j := sqlWordAt(sql, from, "top"); j >= 0 {
			next := skipSQLNumberOrParens(sql, j)
			if p := sqlWordAt(sql, next, "percent"); p >= 0 {
				next = p
			}

			if w := sqlWordAt(sql, next, "with"); w >= 0 {
				if t := sqlWordAt(sql, w, "ties"); t >= 0 {
					next = t
				}
			}

			from = next

			continue
		}

		break
	}

	depth := 0

	for k := from; k < len(sql); k++ {
		switch c := sql[k]; {
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '\'' || c == '"':
			k = skipSQLString(sql, k)
		case depth == 0 && lex.AtWordBoundary(sql, k) && sqlWordAt(sql, k, "from") == k+len("from"):
			return from, k, true
		}
	}

	return from, len(sql), true
}

// findTopLevelSQLWord returns the start offset of the first whole-word
// occurrence of word in sql outside parentheses and quotes, or -1.
func findTopLevelSQLWord(sql, word string) int {
	depth := 0

	for k := 0; k < len(sql); k++ {
		switch c := sql[k]; {
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '\'' || c == '"':
			k = skipSQLString(sql, k)
		case depth == 0 && lex.AtWordBoundary(sql, k) && sqlWordAt(sql, k, word) == k+len(word):
			return k
		}
	}

	return -1
}

// sqlWordAt is the offset just past the word w, which must follow the blanks
// at from, or -1.
func sqlWordAt(sql string, from int, w string) int {
	i := lex.SkipRegexpSpace(sql, from)
	if end, ok := lex.MatchWordFoldAt(sql, i, w); ok {
		return end
	}

	return -1
}

// skipSQLNumberOrParens is the offset past the number, or the parenthesised
// number, that follows TOP.
func skipSQLNumberOrParens(sql string, from int) int {
	i := lex.SkipRegexpSpace(sql, from)

	if i < len(sql) && sql[i] == '(' {
		if c := strings.IndexByte(sql[i:], ')'); c >= 0 {
			return i + c + 1
		}

		return len(sql)
	}

	for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
		i++
	}

	return i
}

// skipSQLString is the offset of the quote that closes the string opened at
// k, or the last byte; a doubled quote is part of the string.
func skipSQLString(sql string, k int) int {
	if end := lex.ClosingQuote(sql, k); end >= 0 {
		return end
	}

	return len(sql) - 1
}

// splitSQLTopLevel splits s at sep outside parentheses and strings.
func splitSQLTopLevel(s string, sep byte) []string {
	var (
		out   []string
		depth int
		last  int
	)

	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '\'' || c == '"':
			i = skipSQLString(s, i)
		case c == sep && depth == 0:
			out = append(out, s[last:i])
			last = i + 1
		}
	}

	return append(out, s[last:])
}

// columnName is the name a SELECT item gives its column: its alias, the last
// word after a blank outside any parentheses, which is the word after AS when
// there is one (`count(*) total`, `u.id AS userId`), else the column itself
// with its table dropped (`u.name`). A call or expression with no alias has
// none.
func columnName(item string) string {
	// T-SQL `alias = expr` form (not `a == b`).
	if end, ok := lex.ScanWord(item, 0); ok {
		eq := lex.SkipRegexpSpace(item, end)
		if eq+1 < len(item) && item[eq] == '=' && item[eq+1] != '=' {
			return item[:end]
		}
	}

	depth, cut := 0, -1

	for i := 0; i < len(item); i++ {
		switch c := item[i]; {
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '\'' || c == '"' || c == '`':
			i = skipSQLString(item, i)
		case c == '[':
			// `[user id]`: a name in brackets holds blanks.
			if end := strings.IndexByte(item[i:], ']'); end >= 0 {
				i += end
			}
		case depth == 0 && lex.IsRegexpSpace(c):
			cut = i
		}
	}

	if cut >= 0 {
		alias := strings.TrimSpace(item[cut:])
		before := strings.TrimRight(item[:cut], " \t\r\n")

		// `a + b` and `a || b` have no alias, and a CASE ends in END: a word
		// after an operator, or the keyword closing an expression, names
		// nothing. (`>` is not counted: it ends a CF tag, `</cfif> total`.)
		if before == "" || strings.ContainsRune("+-*/%|=,&^~(", rune(before[len(before)-1])) || strings.EqualFold(alias, "end") {
			return ""
		}

		return unquoteSQLName(alias)
	}

	if strings.ContainsAny(item, "()+-/|") {
		return ""
	}

	name, _ := lastCut(item, '.')

	return unquoteSQLName(name)
}

// lastCut is the text after the last sep in s, or s.
func lastCut(s string, sep byte) (string, bool) {
	if i := strings.LastIndexByte(s, sep); i >= 0 {
		return s[i+1:], true
	}

	return s, false
}

// unquoteSQLName drops the quoting around a name: "a", [a], `a`.
func unquoteSQLName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) >= 2 {
		switch {
		case name[0] == '"' && name[len(name)-1] == '"', name[0] == '[' && name[len(name)-1] == ']', name[0] == '`' && name[len(name)-1] == '`', name[0] == '\'' && name[len(name)-1] == '\'':
			name = name[1 : len(name)-1]
		default:
		}
	}

	if name == "" || !lex.IsWordStart(name[0]) && name[0] != '_' {
		return ""
	}

	for i := 1; i < len(name); i++ {
		if !lex.IsWord(name[i]) && name[i] != ' ' {
			return ""
		}
	}

	return name
}

// unscoped is a query's name without the scope it is written in:
// `local.rows` and `variables.rows` are `rows` where it is used.
func unscoped(name string) string {
	name = strings.TrimSpace(name)

	for _, scope := range []string{"local.", "variables.", "arguments."} {
		if lex.HasPrefixFold(name, scope) {
			return name[len(scope):]
		}
	}

	return name
}

// isLocalScope reports whether t names a scope whose members are the
// function's own variables.
func isLocalScope(t Token) bool {
	return t.Kind == TokIdent && (strings.EqualFold(t.Value, "local") || strings.EqualFold(t.Value, "variables"))
}

// opensStruct reports whether a `{` after t starts a struct literal, which
// stands where a value does, rather than a block.
func opensStruct(t Token) bool {
	switch t.Kind {
	case TokEquals, TokLParen, TokComma, TokColon, TokLBracket:
		return true
	default:
		return false
	}
}

// MayDeclareQuery reports whether content spells anything that declares a
// query variable. A cheap test, for the per-keystroke callers of
// QueryColumns to ask before they build anything for it.
func MayDeclareQuery(content string) bool {
	// One pass, looking only at the bytes a spelling starts with: three
	// searches of a large file are three passes.
	for i := range len(content) {
		switch content[i] {
		case '<':
			if lex.HasPrefixFold(content[i:], "<cfquery") {
				return true
			}
		case 'q', 'Q':
			if lex.HasPrefixFold(content[i:], "querynew") || lex.HasPrefixFold(content[i:], "queryexecute") {
				return true
			}
		}
	}

	return false
}

// startsAssignment reports whether a word after prev, which follows owner, can
// be the target of an assignment statement: it opens the text or a statement,
// the `>` of a tag, or follows `var`, a type after it, `else`, a condition's parenthesis, or the
// `local.` of a scoped name.
func startsAssignment(prev, owner Token) bool {
	switch prev.Kind {
	case TokSemicolon, TokLBrace, TokRBrace, TokRParen, TokDot, TokGT:
		return true
	case TokIdent:
		switch strings.ToLower(prev.Value) {
		case "var", "cfset", "set", "else", "final", "static":
			return true
		default:
			// `var query users = ...`
			return owner.Kind == TokIdent && strings.EqualFold(owner.Value, "var")
		}
	default:
		return prev == Token{}
	}
}

// blankSQLComments is sql with each `--` and `/* */` comment written over with
// blanks, newlines kept, so a word or a quote in a comment is read as neither.
// A string is stepped over whole.
func blankSQLComments(sql string) string {
	if !strings.Contains(sql, "--") && !strings.Contains(sql, "/*") {
		return sql
	}

	b := []byte(sql)

	blank := func(from, to int) {
		for i := from; i < to && i < len(b); i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}

	for k := 0; k < len(b); k++ {
		switch {
		case b[k] == '\'' || b[k] == '"':
			k = skipSQLString(sql, k)
		case b[k] == '-' && k+1 < len(b) && b[k+1] == '-':
			end := strings.IndexByte(sql[k:], '\n')
			if end < 0 {
				end = len(b) - k
			}

			blank(k, k+end)

			k += end
		case b[k] == '/' && k+1 < len(b) && b[k+1] == '*':
			end := strings.Index(sql[k+2:], "*/")
			if end < 0 {
				end = len(b) - k - 2
			} else {
				end += 2
			}

			blank(k, k+2+end)

			k += 1 + end
		}
	}

	return string(b)
}

// blockTagNames are the tags that hold a branch or a loop: a query inside one is
// declared only if it ran.
var blockTagNames = []string{"cfif", "cfloop", "cfswitch", "cftry", "cfcase", "cfdefaultcase", "cfcatch", "cffinally", "cfwhile"}

// queryTagColumns reports to consider the columns of each <cfquery> named name
// that is not in a skipped place: the query's SELECT, where it opens. setDepth
// is told how many branch tags are open at each, as the token walk counts them.
func queryTagColumns(content, name, qualifier string, qualified bool, inSkip func(int) bool, consider func(int, []string, bool), setDepth func(int)) {
	var openAt, openEnd, openDepth int

	opened := false
	depth := 0

	for _, tag := range CFTags(content, append([]string{"cfquery"}, blockTagNames...)...) {
		if tag.Name != "cfquery" {
			if tag.Close {
				depth = max(depth-1, 0)
			} else {
				depth++
			}

			continue
		}

		if tag.Close {
			if opened {
				cols, known := sqlSelectColumns(content[openEnd:tag.Start])

				setDepth(openDepth)
				consider(openAt, cols, known)
			}

			opened = false

			continue
		}

		v, has := tag.Attr("name")

		switch {
		case has && inSkip(tag.Start):
			opened = false
		case has && strings.Contains(v, "#"):
			// A name computed at run time may be any: what was known of the
			// variable before it no longer holds.
			setDepth(depth)
			consider(tag.Start, nil, false)

			opened = false
		case has && queryTagNameMatches(v, name, qualifier, qualified):
			openAt, openEnd, openDepth, opened = tag.Start, tag.End, depth, true
		default:
			opened = false
		}
	}
}

func queryTagNameMatches(value, name, qualifier string, qualified bool) bool {
	if !qualified {
		return strings.EqualFold(unscoped(value), name)
	}

	value = strings.TrimSpace(value)

	return strings.EqualFold(value, qualifier+"."+name) ||
		strings.EqualFold(qualifier, "local") && strings.EqualFold(value, name)
}

// skips reports whether a declaration at off is left out of the scope: before or
// after its range, or in one of the functions it passes over. A nil scope
// leaves nothing out.
func (sc *QueryScope) skips(off int) bool {
	if sc == nil {
		return false
	}

	if off < sc.From || sc.To > 0 && off >= sc.To {
		return true
	}

	for i := range sc.Skip {
		if off >= sc.Skip[i].Start && off < sc.Skip[i].End {
			return true
		}
	}

	return false
}

// MayDeclareQueryNamed is MayDeclareQuery for the query called name: the text
// spells such a declaration, and spells the name where a variable is set or a
// <cfquery> is named: `name =`, `local.name =`, `name="name"`, `name="local.name"`
// or `name=name`. A dot after a word that is never set that way is not a query's,
// and the tag search and tokenize are not made for it.
func MayDeclareQueryNamed(content, name string) bool {
	if name == "" || !MayDeclareQuery(content) {
		return false
	}

	for from := 0; from < len(content); {
		i := IndexFold(content[from:], name)
		if i < 0 {
			return false
		}

		i += from
		end := i + len(name)
		from = end

		if i > 0 && lex.IsIdent(content[i-1]) || end < len(content) && lex.IsIdent(content[end]) {
			continue
		}

		// `name =`, but not `name ==`: also `local.name =`, whose dot comes before.
		rest := strings.TrimLeft(content[end:], " \t")
		if strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==") {
			return true
		}

		// `name="users"`, `name="local.users"`, `name=users`: the name follows an
		// `=`, past a quote and a scope.
		if followsEquals(content, i) {
			return true
		}
	}

	return false
}

// followsEquals reports whether the word at i follows `=`, past a quote and a
// scope in front of it (`local.`, `variables.`).
func followsEquals(content string, i int) bool {
	j := i

	// A scope before the word.
	if j > 1 && content[j-1] == '.' {
		k := j - 1
		for k > 0 && lex.IsIdent(content[k-1]) {
			k--
		}

		if scope := strings.ToLower(content[k : j-1]); scope == "local" || scope == "variables" {
			j = k
		}
	}

	if j > 0 && (content[j-1] == '"' || content[j-1] == '\'') {
		j--
	}

	before := strings.TrimRight(content[:j], " \t")

	return strings.HasSuffix(before, "=") && !strings.HasSuffix(before, "==")
}

// assignsAt reports whether a word after prev, which follows owner, is the target
// of an assignment statement to the variable of that name: not another object's
// member (`cfg.users = ...`), a struct's key (`{ a = 1, users = ... }`), a named
// argument or a condition, but a statement, or the `local.` form of one.
func assignsAt(prev, owner Token, inLabel bool) bool {
	if prev.Kind == TokComma || prev.Kind == TokDot && !isLocalScope(owner) || prev.Kind == TokLBrace && opensStruct(owner) {
		return false
	}

	return startsAssignment(prev, owner) || inLabel && prev.Kind == TokColon
}

// callTail is the text of a call from just after an argument to its closing
// parenthesis, strings stepped over.
func callTail(content string, from int) string {
	depth := 1

	for i := from; i < len(content); i++ {
		switch content[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return content[from:i]
			}
		case '"', '\'':
			i = skipSQLString(content, i)
		}
	}

	return content[min(from, len(content)):]
}

// returnsNoQuery reports whether the options of a queryExecute, text after the
// SQL, ask for a result that is not a query: a `returntype` that is not
// "query".
func returnsNoQuery(tail string) bool {
	i := IndexFold(tail, "returntype")
	if i < 0 {
		return false
	}

	rest := strings.TrimLeft(tail[i+len("returntype"):], " \t\r\n")
	if rest == "" || rest[0] != '=' && rest[0] != ':' {
		return false
	}

	rest = strings.TrimLeft(rest[1:], " \t\r\n\"'")

	return !lex.HasPrefixFold(rest, "query")
}
