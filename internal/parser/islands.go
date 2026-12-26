package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// A script may hold text that is not script, and the scanner reads all of it as
// code, so SQL's `VARCHAR(255)` and `sum(x)` and a Java method's signature
// became calls: findings for functions nobody called.
//
//	query datasource=ds {``` CREATE TABLE t ( v VARCHAR(255) ) ```}
//	```<cfquery name="q"> select sum(x) from t where a = #f(y)# </cfquery>```
//	obj = java{ public class c { public String execute() { … } } }
//
// blankNonScript replaces that text with spaces before the scan, byte for byte
// and keeping every newline, so no line or offset moves. What a `#...#` holds is
// kept, since it is CFML and a call in it is a call.

// ScriptRegions is the code of src, a script or a function's body in one: the
// script with its tag islands, SQL and Java blanked, offsets kept, and after it
// each tag island as a tag region.
func ScriptRegions(src string) []Region {
	regions := splitTagIslands([]Region{{Kind: RegionScript, Text: src}})
	regions[0].Text = blankNonScript(regions[0].Text)

	return regions
}

// ScriptCode is a script region's text with its SQL and Java blanked, all but
// the #...# expressions in the SQL, offsets kept.
func ScriptCode(src string) string {
	return blankNonScript(src)
}

// blankNonScript is src with its SQL islands and Java blocks blanked, and src
// itself, unchanged and without a copy, when it holds neither.
func blankNonScript(src string) string {
	island := strings.Contains(src, "```")

	java := false
	if !island {
		java = IndexFold(src, "java") >= 0
	}

	if !island && !java {
		return src
	}

	lb := &lazyBytes{src: src}
	changed := false

	if island {
		changed = blankIslands(lb, src) || changed
	}

	if island || java {
		changed = blankJavaBlocks(lb, src) || changed
	}

	if !changed {
		return src
	}

	return string(lb.b)
}

// lazyBytes is src as a writable copy made on the first write. A file that
// mentions "java" (createObject( "java", … ) is everywhere) almost never holds a
// block to blank, and copying it twice to find that out was most of this
// function's cost.
type lazyBytes struct {
	src string
	b   []byte
}

func (l *lazyBytes) get() []byte {
	if l.b == nil {
		l.b = []byte(l.src)
	}

	return l.b
}

// blankIslands blanks the SQL in the triple-backtick islands of src: the whole
// body of a script `query { … }`, and the body of each <cfquery> in any island.
func blankIslands(b *lazyBytes, src string) bool {
	changed := false

	for _, is := range scriptIslands(src) {
		if is.query != "" {
			blankKeepingExpressions(b, src, is.from, is.end)

			changed = true
		} else if blankQueryBodies(b, src, is.from, is.end) {
			changed = true
		}
	}

	return changed
}

// ScriptQuery is the SQL of a script-syntax query, `query name="q" { ```…``` }`.
type ScriptQuery struct {
	Head       string // `query name="q"`
	Start, End int    // of the SQL, between the backticks
}

// ScriptQueries are the script-syntax queries in src, a script.
func ScriptQueries(src string) []ScriptQuery {
	var out []ScriptQuery

	for _, is := range scriptIslands(src) {
		if is.query != "" {
			out = append(out, ScriptQuery{Head: is.query, Start: is.from, End: is.end})
		}
	}

	return out
}

// scriptIsland is a ```…``` in a script: from and end bound what is between the
// backticks, and query is the statement it is the body of when that is a
// query's (`query name="q"`), whose island is SQL. Any other holds tags.
type scriptIsland struct {
	from, end int
	query     string
}

// islandBracket is an open bracket around the code scriptIslands reads.
type islandBracket struct {
	query int // where the query statement being read in it starts, or -1
	head  int // where the query statement whose body it opens starts, or -1
	at    int
}

// scriptIslands are src's islands: each ``` the script scanner meets as code,
// not in a string or a comment, to the next ```. A query statement is followed
// by bracket, since its attributes may hold some: `query params=[ { value: 1 }
// ] {`.
func scriptIslands(src string) []scriptIsland {
	if !strings.Contains(src, "```") {
		return nil
	}

	var (
		out          []scriptIsland
		before, prev Token
		base         = 0
		sc           = NewScriptScanner(src)
		open         = []islandBracket{{query: -1, head: -1}}
	)

	for tok := sc.NextSkipComments(); tok.Kind != TokEOF; tok = sc.NextSkipComments() {
		tok.Offset += base
		top := &open[len(open)-1]

		switch tok.Kind {
		case TokSemicolon:
			top.query = -1
		case TokEquals:
			if prev.Kind == TokIdent && before.Kind == TokIdent && identEq(before.Value, "query") {
				top.query = before.Offset
			}
		case TokLParen, TokLBracket:
			open = append(open, islandBracket{query: -1, head: -1})
		case TokLBrace:
			head := -1

			switch {
			case prev.Kind == TokIdent && identEq(prev.Value, "query"):
				head = prev.Offset
			case prev.Kind != TokEquals && prev.Kind != TokColon:
				head = top.query
			}

			open = append(open, islandBracket{query: -1, head: head, at: tok.Offset})
		case TokRParen, TokRBracket, TokRBrace:
			if len(open) == 1 {
				break
			}

			open = open[:len(open)-1]
			if top.head >= 0 {
				open[len(open)-1].query = -1
			}
		default:
			if tok.Value != "`" || !strings.HasPrefix(src[tok.Offset:], "```") {
				break
			}

			is := scriptIsland{from: tok.Offset + 3}

			length := strings.Index(src[is.from:], "```")
			if length < 0 {
				return out
			}

			is.end = is.from + length
			if prev.Kind == TokLBrace && top.head >= 0 {
				is.query = strings.TrimSpace(src[top.head:top.at])
			}

			out = append(out, is)
			base = is.end + 3
			sc = NewScriptScanner(src[base:])
		}

		before, prev = prev, tok
	}

	return out
}

// blankQueryBodies blanks the text between each <cfquery …> and </cfquery> in
// src[from:to], and reports whether it blanked any.
func blankQueryBodies(b *lazyBytes, src string, from, to int) bool {
	changed := false

	for pos := from; pos < to; {
		q := IndexFoldFrom(src[:to], "<cfquery", pos)
		if q < 0 {
			break
		}

		afterName := q + len("<cfquery")
		if afterName < to && lex.IsWord(src[afterName]) {
			pos = afterName

			continue
		}

		gt := tagEndIndex(src[afterName:to])
		if gt < 0 {
			break
		}

		body := afterName + gt + 1

		closeAt := IndexFoldFrom(src[:to], "</cfquery>", body)
		if closeAt < 0 {
			closeAt = to
		}

		blankKeepingExpressions(b, src, body, closeAt)

		changed = true
		pos = closeAt
	}

	return changed
}

// blankKeepingExpressions replaces the bytes of src[from:to] with spaces, except
// newlines and the expression inside each #...# span, which is left to be read
// as the script it is. The hashes themselves go.
func blankKeepingExpressions(lb *lazyBytes, src string, from, to int) {
	spans := interpolatedSpans(src[from:to])
	b := lb.get()
	next := 0

	for i := from; i < to; i++ {
		for next < len(spans) && i >= from+spans[next].end {
			next++
		}

		if next < len(spans) && i >= from+spans[next].start {
			continue
		}

		if b[i] != '\n' && b[i] != '\r' {
			b[i] = ' '
		}
	}
}

// blankJavaBlocks blanks the body of each `java { … }` block in src, and reports
// whether it blanked any.
func blankJavaBlocks(lb *lazyBytes, src string) bool {
	changed := false

	for pos := 0; pos < len(src); {
		j := IndexFoldFrom(src, "java", pos)
		if j < 0 {
			break
		}

		pos = j + len("java")

		if j > 0 && (lex.IsWord(src[j-1]) || src[j-1] == '.' || src[j-1] == '"' || src[j-1] == '\'') {
			continue
		}

		open := pos
		for open < len(src) && isWhitespace(src[open]) {
			open++
		}

		if open >= len(src) || src[open] != '{' {
			continue
		}

		closeAt := javaBlockEnd(src, open)
		if closeAt < 0 {
			continue
		}

		b := lb.get()

		for i := open + 1; i < closeAt; i++ {
			if b[i] != '\n' && b[i] != '\r' {
				b[i] = ' '
			}
		}

		changed = true
		pos = closeAt
	}

	return changed
}

// javaBlockEnd is the offset of the '}' that closes the '{' at open, reading the
// Java between them for what holds a brace that is not a block: strings,
// character literals and comments. -1 when it does not close.
func javaBlockEnd(src string, open int) int {
	depth := 0

	for i := open; i < len(src); i++ {
		switch c := src[i]; c {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		case '"', '\'':
			for i++; i < len(src) && src[i] != c; i++ {
				if src[i] == '\\' {
					i++
				}
			}
		case '/':
			switch {
			case i+1 < len(src) && src[i+1] == '/':
				for i < len(src) && src[i] != '\n' {
					i++
				}
			case i+1 < len(src) && src[i+1] == '*':
				end := strings.Index(src[i+2:], "*/")
				if end < 0 {
					return -1
				}

				i += 2 + end + 1
			}
		}
	}

	return -1
}

// A script may also hold CFML tags, in a Lucee tag island:
//
//	function render() {
//		```<cfoutput>#greeting()#</cfoutput>```
//	}
//
// The grammar reads the island's content as tag CFML (cfml_template). The
// script scanner read it as script, so a <cfset x = …> became an assignment
// whose value ran on past the island into the next statement, a tag's
// attribute became one too, and a <cffunction> in one was no function.
// splitTagIslands blanks each island in its script region, byte for byte and
// keeping every newline, and gives its content a tag region of its own after
// that script region, so every reader of regions reads it as tags. The
// region-level parse files what that tag region holds under the script
// function around it. A query's SQL island is left to blankNonScript.

// splitTagIslands is regions with each script region's tag islands cut out
// into tag regions of their own; regions itself when there are none.
func splitTagIslands(regions []Region) []Region {
	var out []Region

	for i := range regions {
		r := regions[i]

		var islands [][2]int
		if r.Kind == RegionScript && strings.Contains(r.Text, "```") {
			islands = tagIslands(r.Text)
		}

		if len(islands) == 0 {
			if out != nil {
				out = append(out, r)
			}

			continue
		}

		if out == nil {
			out = append(make([]Region, 0, len(regions)+len(islands)), regions[:i]...)
		}

		text := r.Text
		b := []byte(text)

		for _, is := range islands {
			for j := is[0] - 3; j < is[1]+3; j++ {
				if b[j] != '\n' && b[j] != '\r' {
					b[j] = ' '
				}
			}
		}

		r.Text = string(b)
		out = append(out, r)

		prevPos := 0
		line := r.StartLine

		for _, is := range islands {
			line += strings.Count(text[prevPos:is[0]], "\n")
			prevPos = is[0]

			out = append(out, Region{
				Kind:      RegionTag,
				StartLine: line,
				Text:      text[is[0]:is[1]],
				Offset:    r.Offset + is[0],
				Island:    true,
			})
		}
	}

	if out == nil {
		return regions
	}

	return out
}

// tagIslands are the content spans of src's tag islands: each ``` the script
// scanner meets as code, not in a string or a comment, to the next ```. A
// query's SQL island is not one.
func tagIslands(src string) [][2]int {
	var out [][2]int

	for _, is := range scriptIslands(src) {
		if is.query == "" {
			out = append(out, [2]int{is.from, is.end})
		}
	}

	return out
}
