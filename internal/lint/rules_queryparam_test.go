package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// cfqueryParamExprs lints src with only CFQUERYPARAM_REQ enabled and returns
// the flagged expressions, in order.
func cfqueryParamExprs(t *testing.T, src string) []string {
	t.Helper()

	dir := t.TempDir()
	rc := `{"inheritParent": false, "includes": [{"code": "CFQUERYPARAM_REQ"}]}`

	if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, "repo.cfc")
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	for i := range run.Issues {
		msg := run.Issues[i].Message
		if msg == "" && len(run.Issues[i].Locations) > 0 {
			msg = run.Issues[i].Locations[0].Message
		}

		_, after, _ := strings.Cut(msg, "variable '")
		out = append(out, strings.TrimSuffix(after, "'."))
	}

	return out
}

// A `#...#` inside a string argument of an interpolated call is part of that
// call, not the end of it. Cutting at every '#' reported each call as three
// fragments: `helper(value="`, the inner expression, and `")`.
func TestCFQueryParamNestedHashInStringArg(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfcomponent>`,
		`<cfquery name="q">`,
		`  SELECT id FROM t`,
		`  WHERE 1 = 1`,
		`  AND #sqlHelper.searchClause(fieldName="title", value="#chr(n)#")#`,
		`  AND #fmt(a='#x#', b="say ""hi"" ##1")#`,
		`  AND x = '#arguments.raw#'`,
		`  AND y = #helper(ARGUMENTS["field#n#"])#`,
		`  AND #sqlHelper.searchClause(fieldName="code",`,
		`  value="#arguments.code#")#`,
		`</cfquery>`,
		`</cfcomponent>`,
	}, "\n")

	want := []string{
		`sqlHelper.searchClause(fieldName="title", value="#chr(n)#")`,
		`fmt(a='#x#', b="say ""hi"" ##1")`,
		`arguments.raw`,
		`helper(ARGUMENTS["field#n#"])`,
		"sqlHelper.searchClause(fieldName=\"code\",\n  value=\"#arguments.code#\")",
	}

	if got := cfqueryParamExprs(t, src); !slices.Equal(got, want) {
		t.Errorf("flagged expressions:\n got %q\nwant %q", got, want)
	}
}

// An apostrophe in the SQL text right after an expression must not make the
// scanner swallow the rest of the query.
func TestCFQueryParamApostropheAfterHash(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfquery name="q">`,
		`  SELECT '#a#' AS one, '#b#' AS two`,
		`  FROM t WHERE n = 'O''Brien' AND z = #c#`,
		`</cfquery>`,
	}, "\n")

	want := []string{"a", "b", "c"}

	if got := cfqueryParamExprs(t, src); !slices.Equal(got, want) {
		t.Errorf("flagged expressions: got %q, want %q", got, want)
	}
}
