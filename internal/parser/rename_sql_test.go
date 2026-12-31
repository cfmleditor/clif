package parser

import (
	"errors"
	"strings"
	"testing"
)

// In a query of queries the tables are variables: a rename that left them did
// not fail until the query ran.
func TestRenameFollowsAQueryOfQueries(t *testing.T) {
	const (
		head = "component {\n function f() {\n  var ¦rows = queryNew( \"a\" );\n  "
		tail = "\n  return rows;\n }\n}"
		qoq  = ", {}, { dbtype: \"query\" } );"
		runs = "\n  queryExecute( \"select a from other\"" + qoq
	)

	for _, c := range []struct{ name, code, want string }{
		{"a table", `queryExecute( "select a from rows order by a"` + qoq, `queryExecute( "select a from N order by a"` + qoq},
		{
			"with its columns, among others",
			`queryExecute( "SELECT rows.a, b.rows FROM b, Rows WHERE rows.a = 'rows' AND b.a = #rows.a#"` + qoq,
			`queryExecute( "SELECT N.a, b.rows FROM b, N WHERE N.a = 'rows' AND b.a = #N.a#"` + qoq,
		},
		{"a join", `new Query( sql = 'select 1 from x join rows on 1 = 1', dbtype = "query" );`, `new Query( sql = 'select 1 from x join N on 1 = 1', dbtype = "query" );`},
		{"the database's table", `queryExecute( "select a from rows" );` + runs, `queryExecute( "select a from rows" );` + runs},
		{
			"another datasource's", `queryExecute( "select a from rows", {}, { datasource: "d" } );` + runs,
			`queryExecute( "select a from rows", {}, { datasource: "d" } );` + runs,
		},
		{"no query of queries", `x = "a page from rows of them";`, `x = "a page from rows of them";`},
		{"not a table", `queryExecute( "select rows from other"` + qoq, `queryExecute( "select rows from other"` + qoq},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := renameLocal(t, head+c.code+tail)
			want := strings.NewReplacer("¦rows", "N", "return rows", "return N").Replace(head + c.want + tail)

			if err != nil || got != want {
				t.Errorf("err %v, got:\n%s\nwant:\n%s", err, got, want)
			}
		})
	}

	for name, code := range map[string]string{
		"SQL held in a variable": `var sql = "select a from rows";` + runs,
		"options in a variable":  `queryExecute( "select a from rows", {}, options );` + runs,
		"a table's alias":        `queryExecute( "select rows.a from rows, other rows"` + qoq,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := renameLocal(t, head+code+tail); !errors.Is(err, ErrNotRenameable) {
				t.Errorf("err %v, renamed to:\n%s", err, got)
			}
		})
	}
}
