package formatter

import (
	"strings"
	"testing"
)

// formatQueryBody formats sql in a <cfquery> with queryFormat on, checks that a
// second format changes nothing, and answers its lines joined by a space.
func formatQueryBody(t *testing.T, sql string) string {
	t.Helper()

	opts := testOpts()
	opts.QueryFormat = true
	opts.WhitespaceOnly = true
	opts.QueryLineWidth = 200

	src := "<cfquery name=\"q\">" + sql + "</cfquery>\n"

	for range 2 {
		out, err := Format([]byte(src), parse(t, src), &opts)
		if err != nil {
			t.Fatalf("format %q: %v", sql, err)
		}

		if src != "<cfquery name=\"q\">"+sql+"</cfquery>\n" && src != string(out) {
			t.Errorf("formatting %q again changed it:\n%s\nto:\n%s", sql, src, out)
		}

		src = string(out)
	}

	body := strings.TrimSuffix(strings.TrimPrefix(src, "<cfquery name=\"q\">\n"), "</cfquery>\n")

	return strings.Join(strings.Fields(body), " ")
}

// TestQueryLayoutKeepsWhatTheSQLSays: laid out with queryFormat, a query says to
// the database what it said before.
func TestQueryLayoutKeepsWhatTheSQLSays(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{
			"names keep their case", "select UserName, u.EMail from tUsers U where dbo.fnFoo(UserName) = 1",
			"SELECT UserName, u.EMail FROM tUsers U WHERE dbo.fnFoo(UserName) = 1",
		},
		{
			"a doubled quote", "select a from t where a in ('it''s') and (b = 'it''s') and f('it''s') = 1",
			"SELECT a FROM t WHERE a IN ( 'it''s' ) AND ( b = 'it''s' ) AND f('it''s') = 1",
		},
		{
			"a prefixed string", "select a from t where f(N'x', 1) = N'y' and a in (N'z')",
			"SELECT a FROM t WHERE f(N'x', 1) = N'y' AND a IN ( N'z' )",
		},
		{
			"a name built with an expression", "select a from t where b in (seq_#id#, 2)",
			"SELECT a FROM t WHERE b IN ( seq_#id#, 2 )",
		},
		{
			"no space in a call", "select now(), curdate(), date_add(x, interval 1 day), left(a,2), std( a ) from t",
			"SELECT now(), curdate(), date_add(x, interval 1 day), LEFT(a, 2), std(a) FROM t",
		},
		{
			"left and right as functions", "select a from t left join x on(a=b) where x in(1) and right(a,1)=2",
			"SELECT a FROM t LEFT JOIN x ON ( a = b ) WHERE x IN ( 1 ) AND RIGHT(a, 1) = 2",
		},
		{"a table and its columns", "insert into t(a,b) values(1,2)", "INSERT INTO t ( a, b ) VALUES ( 1, 2 )"},
		{"a call by an expression", "select #fn#(a) b from t", "SELECT #fn#(a) b FROM t"},
		{
			"a tag after a comparison", "select a from t where a>=<cfqueryparam value=\"1\"> and b!=<cfqueryparam value=\"2\">",
			"SELECT a FROM t WHERE a >= <cfqueryparam value=\"1\" /> AND b != <cfqueryparam value=\"2\" />",
		},
		{"an arrow", "select b->>'x', c->'y' from t", "SELECT b ->> 'x', c ->'y' FROM t"},
		{"a concatenation", "select a from t where e||f = 'x'", "SELECT a FROM t WHERE e ||f = 'x'"},
		{"a containment test", "select a from t where d @> '1'", "SELECT a FROM t WHERE d @> '1'"},
		{"a negative number", "select a from t where h=-1 and i=@x", "SELECT a FROM t WHERE h = -1 AND i = @x"},
		{
			"a cfif after a name", "select a from t where b = c <cfif x>or c = 3</cfif> and e = 1",
			"SELECT a FROM t WHERE b = c <cfif x>or c = 3</cfif> AND e = 1",
		},
		{
			"a cfif inside a name", "select a from t_<cfif x>a<cfelse>b</cfif>_c",
			"SELECT a FROM t_<cfif x>a<cfelse>b</cfif>_c",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatQueryBody(t, tt.src); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}
