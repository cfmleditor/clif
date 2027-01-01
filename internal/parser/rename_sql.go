package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// QueriesQueries reports whether text, the attributes of a query or code that
// runs one, asks for a query of queries: `dbtype="query"`, `{ dbtype: "query" }`,
// `setDBType( "query" )`.
func QueriesQueries(text string) bool {
	for pos := 0; ; {
		at := IndexFold(text[pos:], "dbtype")
		if at < 0 {
			return false
		}

		pos += at + len("dbtype")

		value := strings.TrimLeft(text[pos:], " \t\r\n=:(\"'")
		if lex.HasPrefixFold(value, "query") && (len(value) == len("query") || !lex.IsWord(value[len("query")])) {
			return true
		}
	}
}

// sqlUse is what a string of SQL means by a variable's name.
type sqlUse uint8

const (
	sqlNoUse    sqlUse = iota
	sqlRenames         // in a query of queries: a table that is the variable
	sqlRefuses         // it may be the variable, or the database's table
	sqlSeparate        // the database's table
)

// renameInSQL renames the variable in the string toks[i] when that is the SQL of
// a query of queries, `queryExecute( "select a from rows", {}, { dbtype: "query" } )`,
// which reads the variable by its name, and refuses the rename when it cannot
// tell whether it is.
func (w *renameWalk) renameInSQL(text string, toks []Token, i, base int) {
	if w.name == "" || w.mentionOnly || lex.IndexFold(toks[i].Value, w.name) < 0 {
		return
	}

	ranges, alias := tablesNamed(toks[i].Value, w.name)
	if len(ranges) == 0 {
		return
	}

	switch use := usedBySQL(text, toks, i); {
	case use == sqlRenames && !alias:
		for _, r := range ranges {
			at := base + toks[i].Offset
			w.ranges = append(w.ranges, [2]int{at + r[0], at + r[1]})
		}
	case use == sqlRenames || use == sqlRefuses:
		w.fail("the function runs a query of queries, whose SQL may read '" + w.name + "' in a way no rename can follow")
	default:
	}
}

// usedBySQL reports what the SQL in toks[i] reads its tables from, by the calls
// it is an argument of.
func usedBySQL(text string, toks []Token, i int) sqlUse {
	if !QueriesQueries(text) {
		return sqlNoUse
	}

	depth := 0

	for j := i - 1; j >= 0; j-- {
		switch toks[j].Kind {
		case TokRParen, TokRBrace, TokRBracket:
			depth++
		case TokLParen, TokLBrace, TokLBracket:
			if depth > 0 {
				depth--

				continue
			}

			if toks[j].Kind != TokLParen {
				return sqlRefuses
			}

			end := matching(toks, j, TokLParen, TokRParen)
			if end < 0 {
				return sqlRefuses
			}

			args := text[toks[j].Offset:toks[end].Offset]

			switch {
			case QueriesQueries(args):
				return sqlRenames
			case j > 0 && strings.EqualFold(toks[j-1].Value, "queryExecute"):
				// Without options, or with others, it is the database's.
				if lex.IndexFold(args, "datasource") >= 0 || argumentCount(toks[j+1:end]) < 3 {
					return sqlSeparate
				}

				return sqlRefuses
			}
		default:
		}
	}

	return sqlRefuses
}

// argumentCount is the number of arguments in toks, those between a call's
// parentheses.
func argumentCount(toks []Token) int {
	count, depth := 1, 0

	for _, t := range toks {
		switch t.Kind {
		case TokLParen, TokLBrace, TokLBracket:
			depth++
		case TokRParen, TokRBrace, TokRBracket:
			depth--
		case TokComma:
			if depth == 0 {
				count++
			}
		default:
		}
	}

	return count
}

// tablesNamed is where sql, a string with its quotes, reads from the table
// name: after a FROM or a JOIN, and as `name.column`. alias is set when it also
// calls something by that name, a column or a table's alias.
func tablesNamed(sql, name string) (ranges [][2]int, alias bool) {
	var (
		tables, afterTable, read bool
		quote                    = sql[0]
	)

	for i := 1; i < len(sql); {
		c := sql[i]

		switch {
		case c == '#':
			if end := hashEnd(sql, i); end > i {
				i = end
			}

			i++

			continue
		case c == '\'' && quote != '\'':
			// A value of the SQL's own.
			if end := strings.IndexByte(sql[i+1:], '\''); end >= 0 {
				i += end + 1
			}

			i++

			continue
		case c == '\'' && quote == '\'' && i+1 < len(sql) && sql[i+1] == '\'':
			// A SQL string literal written with CFML-escaped quotes (`''...''`);
			// inside it an escaped SQL quote is `''''`.
			i += 2

			for i < len(sql) {
				if sql[i] == '\'' && i+1 < len(sql) && sql[i+1] == '\'' {
					i += 2
					if i+1 < len(sql) && sql[i] == '\'' && sql[i+1] == '\'' {
						i += 2

						continue
					}

					break
				}

				i++
			}

			continue
		case !lex.IsWord(c):
			if c == ',' || c == '(' {
				afterTable = false
			}

			i++

			continue
		}

		start := i
		for i < len(sql) && lex.IsWord(sql[i]) {
			i++
		}

		word := sql[start:i]
		qualifies := i < len(sql) && sql[i] == '.'

		switch strings.ToLower(word) {
		case "from", "join":
			tables, afterTable = true, false

			continue
		case "select", "where", "on", "group", "order", "having", "union":
			tables = false

			continue
		}

		if !strings.EqualFold(word, name) {
			afterTable = tables

			continue
		}

		switch {
		case sql[start-1] == '.':
			// A column of a table: `t.rows`.
		case qualifies:
			ranges = append(ranges, [2]int{start, i})
		case tables && !afterTable:
			ranges = append(ranges, [2]int{start, i})
			afterTable, read = true, true
		default:
			alias = true
		}
	}

	if !read {
		return nil, false
	}

	return ranges, alias
}
