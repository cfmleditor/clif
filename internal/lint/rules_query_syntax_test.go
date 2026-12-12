package lint

import (
	"slices"
	"strings"
	"testing"
)

func TestSQLSemicolon_CFQuery(t *testing.T) {
	src := `<cfquery name="q1" datasource="dsn">
	SELECT id FROM users;
</cfquery>
<cfquery name="q2" datasource="dsn">
	DELETE FROM temp;
	INSERT INTO temp VALUES (1);
</cfquery>
<cfquery name="q3" dbtype="query">
	SELECT id FROM q1;
</cfquery>
<cfquery name="q4" datasource="dsn">
	SELECT id FROM users
	WHERE a<b AND c>d;
</cfquery>
<cfquery name="q5" datasource="dsn">
	SELECT id FROM users
	WHERE x<cfid AND y>1;
</cfquery>
`

	issues := runNativeRuleIssues(t, "queries.cfm", "SQL_SEMICOLON", src)

	var lines []int

	for i := range issues {
		for j := range issues[i].Locations {
			lines = append(lines, issues[i].Locations[j].Line)
		}
	}

	want := []int{2, 5, 6, 9, 13, 17}
	if !slices.Equal(lines, want) {
		t.Errorf("SQL_SEMICOLON lines = %v, want %v", lines, want)
	}
}

func TestSQLSemicolon_IgnoresSafeContexts(t *testing.T) {
	src := `<cfquery name="q" datasource="dsn">
	<!--- SELECT id FROM users; <!--- nested; ---> --->
	SELECT 'a;b' AS semi,
	       'it''s;fine' AS escaped,
	       "col;name" AS dq,
	       ` + "`bt;name`" + ` AS bt,
	       '#listAppend(a, b, ";")#' AS exprInStr,
	       '<cfif x eq "a">;inside</cfif>' AS tagInStr
	FROM users
	WHERE id IN (<cfqueryparam value="#ids#" cfsqltype="cf_sql_integer" list="true" separator=";">)
	  AND code = #listFirst(items, ";")#
	  AND note = '##;##'
</cfquery>
<cfscript>
	var x = 1;
	var y = "SELECT id FROM users;";
</cfscript>
`

	if issues := runNativeRuleIssues(t, "clean.cfm", "SQL_SEMICOLON", src); len(issues) != 0 {
		t.Errorf("expected no SQL_SEMICOLON findings, got %+v", issues)
	}
}

func TestSQLSemicolon_NotReportedInsideSQLComments(t *testing.T) {
	src := `<cfquery name="q" datasource="dsn">
	-- SELECT id FROM old_users;
	/* DELETE FROM old_users; */
	SELECT id FROM users
</cfquery>
`

	if issues := runNativeRuleIssues(t, "commented.cfm", "SQL_SEMICOLON", src); len(issues) != 0 {
		t.Errorf("expected no SQL_SEMICOLON inside SQL comments, got %+v", issues)
	}
}

func TestSQLSemicolon_ScriptQueries(t *testing.T) {
	src := `component {
	function run() {
		queryExecute("SELECT id FROM users;");
		queryExecute("SELECT id FROM users");
		queryExecute('SELECT ''a;b'' FROM users');
		queryExecute('SELECT ''a'' FROM users;');
		q.setSQL("SELECT id FROM users;");
		queryExecute(params = {}, sql = "SELECT id FROM users;");
		queryExecute("SELECT id " & "FROM users;");
		queryExecute("SELECT 'a" & ";b' FROM users");
		queryExecute("SELECT id FROM " & tableName & ";");
		queryExecute(params: {}, sql: "SELECT id FROM users;");
		queryExecute(useAlt == true ? "SELECT 1;" : "SELECT 2;");
	}
}
`

	issues := runNativeRuleIssues(t, "svc.cfc", "SQL_SEMICOLON", src)

	var lines []int

	for i := range issues {
		for j := range issues[i].Locations {
			lines = append(lines, issues[i].Locations[j].Line)
		}
	}

	want := []int{3, 6, 7, 8, 9, 11, 12, 13, 13}
	if !slices.Equal(lines, want) {
		t.Errorf("SQL_SEMICOLON script lines = %v, want %v", lines, want)
	}
}

func TestSQLComment_CFQuery(t *testing.T) {
	src := `<cfquery name="q" datasource="dsn">
	-- fetch active users
	SELECT /* all ids */ id
	FROM users
	/*
	   multi-line SQL comment
	*/
	WHERE active = 1 -- inline comment
</cfquery>
`

	issues := runNativeRuleIssues(t, "comments.cfm", "SQL_COMMENT", src)

	type hit struct {
		line int
		kind string
	}

	var got []hit

	for i := range issues {
		for j := range issues[i].Locations {
			loc := issues[i].Locations[j]
			got = append(got, hit{line: loc.Line, kind: loc.Variable})
		}
	}

	want := []hit{
		{line: 2, kind: "--"},
		{line: 3, kind: "/*"},
		{line: 5, kind: "/*"},
		{line: 8, kind: "--"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("SQL_COMMENT hits = %+v, want %+v", got, want)
	}
}

func TestSQLComment_IgnoresCFMLCommentsAndSafeContexts(t *testing.T) {
	src := `<cfquery name="q" datasource="dsn">
	<!--- CFML comment <!--- nested CFML comment ---> --->
	SELECT '-- not a comment' AS a,
	       '/* also not a comment */' AS b,
	       "col--name" AS c,
	       '<cfif x eq "a">--tag</cfif>' AS d
	FROM users
	WHERE label = <cfqueryparam value="a--b/*c*/" cfsqltype="cf_sql_varchar">
	  AND n = #count--#
</cfquery>
<cfscript>
	// CFScript line comment outside SQL
	/* CFScript block comment outside SQL */
	queryExecute(/* arg comment */ "SELECT id FROM users");
</cfscript>
`

	if issues := runNativeRuleIssues(t, "clean_comments.cfm", "SQL_COMMENT", src); len(issues) != 0 {
		t.Errorf("expected no SQL_COMMENT findings, got %+v", issues)
	}
}

func TestSQLComment_ScriptQueries(t *testing.T) {
	src := `component {
	function run() {
		queryExecute("SELECT id FROM users -- trailing");
		q.setSQL("SELECT /* hint */ id FROM users");
		queryExecute("SELECT '-- safe' FROM users");
		queryExecute(params = {}, sql = "SELECT id FROM users /* block */");
	}
}
`

	issues := runNativeRuleIssues(t, "svc_comments.cfc", "SQL_COMMENT", src)

	var lines []int

	for i := range issues {
		for j := range issues[i].Locations {
			lines = append(lines, issues[i].Locations[j].Line)
		}
	}

	want := []int{3, 4, 6}
	if !slices.Equal(lines, want) {
		t.Errorf("SQL_COMMENT script lines = %v, want %v", lines, want)
	}
}

func TestQuerySyntaxRules_SuppressedByCFLintIgnore(t *testing.T) {
	src := `<cfquery name="q" datasource="dsn">
	<!--- @CFLintIgnore SQL_COMMENT --->
	-- intentional comment
	<!--- @CFLintIgnore SQL_SEMICOLON --->
	SELECT id FROM users;
</cfquery>
`

	if issues := runNativeRuleIssues(t, "suppressed.cfm", "SQL_COMMENT", src); len(issues) != 0 {
		t.Errorf("expected SQL_COMMENT to be suppressed, got %+v", issues)
	}

	if issues := runNativeRuleIssues(t, "suppressed.cfm", "SQL_SEMICOLON", src); len(issues) != 0 {
		t.Errorf("expected SQL_SEMICOLON to be suppressed, got %+v", issues)
	}
}

func TestQuerySyntaxRules_ExactColumns(t *testing.T) {
	src := "component {\n\tfunction run() {\n\t\tqueryExecute('SELECT ''a'' FROM users;');\n\t\tqueryExecute(\"SELECT id FROM users -- note\");\n\t}\n}\n"

	semiIssues := runNativeRuleIssues(t, "cols.cfc", "SQL_SEMICOLON", src)
	if len(semiIssues) != 1 || len(semiIssues[0].Locations) != 1 {
		t.Fatalf("expected 1 SQL_SEMICOLON issue, got %+v", semiIssues)
	}

	loc := semiIssues[0].Locations[0]
	// Line 3: `\t\tqueryExecute('SELECT ''a'' FROM users;');` — `;` is at 1-based column 40.
	if loc.Line != 3 || loc.Column != 40 {
		t.Errorf("SQL_SEMICOLON pos = %d:%d, want 3:40", loc.Line, loc.Column)
	}

	commentIssues := runNativeRuleIssues(t, "cols.cfc", "SQL_COMMENT", src)
	if len(commentIssues) != 1 || len(commentIssues[0].Locations) != 1 {
		t.Fatalf("expected 1 SQL_COMMENT issue, got %+v", commentIssues)
	}

	cloc := commentIssues[0].Locations[0]
	// Line 4: `\t\tqueryExecute("SELECT id FROM users -- note");` — `--` starts at 1-based column 38.
	if cloc.Line != 4 || cloc.Column != 38 {
		t.Errorf("SQL_COMMENT pos = %d:%d, want 4:38", cloc.Line, cloc.Column)
	}
}

func TestSQLExpressionContexts(t *testing.T) {
	for _, src := range []string{
		`<cfscript>q = queryExecute(("SELECT 1; -- note"));</cfscript>`,
		`<cfset q = queryExecute("SELECT 1; -- note")>`,
		`<cfscript>q.setSQL(sql = ("SELECT " & ("1; -- note")));</cfscript>`,
		`<cfquery name="q">SELECT [part]];--name] FROM items; -- note</cfquery>`,
		`<cfscript>queryExecute("SELECT [a;/*b*/] FROM items; -- note");</cfscript>`,
	} {
		for code, marker := range map[string]string{"SQL_SEMICOLON": "; -- note", "SQL_COMMENT": "-- note"} {
			issues := runNativeRuleIssues(t, "queries.cfm", code, src)
			if len(issues) != 1 || len(issues[0].Locations) != 1 || issues[0].Locations[0].Column != strings.Index(src, marker)+1 {
				t.Errorf("%s in %s got %+v", code, src, issues)
			}
		}
	}
}

func TestSQLIgnoresNonQueryStrings(t *testing.T) {
	const src = `<cfset text = 'queryExecute("SELECT 1; -- note")'>
	<cfscript>queryExecute(build("x; -- note"), {label:"y; -- note"});</cfscript>`
	for _, code := range []string{"SQL_SEMICOLON", "SQL_COMMENT"} {
		if issues := runNativeRuleIssues(t, "queries.cfm", code, src); len(issues) > 0 {
			t.Errorf("%s got %+v", code, issues)
		}
	}
}

func BenchmarkSQLSyntax(b *testing.B) {
	for _, tc := range []struct {
		name, line string
		count      int
	}{
		{"mixed", `<cfset x=1><cfset y=2><cfset q=queryExecute("select 1;")>`, 200},
		{"sparse", strings.Repeat(`<cfset x=1>`, 99) + `<cfset q=queryExecute("select 1;")>`, 6},
		{"script", `queryExecute("select 1;");`, 200},
	} {
		b.Run(tc.name, func(b *testing.B) {
			src := strings.Repeat(tc.line+"\n", tc.count)
			if tc.name == "script" {
				src = "<cfscript>" + src + "</cfscript>"
			}

			data := []byte(src)

			b.ReportAllocs()

			for b.Loop() {
				if got := len(analyzeQuerySyntax(&FileContext{Content: data}).semicolons); got != tc.count {
					b.Fatalf("got %d semicolons", got)
				}
			}
		})
	}
}

func TestSQLTagWalkDefersNameIndex(t *testing.T) {
	const src = `<cfset q=queryExecute("select 1;", {ignored:";"})>
<cfif check()><cfset q=queryExecute("select ""a;b""" & ";")></cfif>
<cfreturn queryExecute(sql="select 3;")>`

	fc := &FileContext{Content: []byte(src)}

	got := analyzeQuerySyntax(fc).semicolons

	want := []int{strings.Index(src, "1;") + 1, strings.Index(src, `& ";`) + 3, strings.Index(src, "3;") + 1}
	if !slices.Equal(got, want) {
		t.Fatalf("offsets %v, want %v", got, want)
	}

	if fc.tagsByKey != nil {
		t.Fatal("SQL walk built the tag name index")
	}

	if tags := fc.Tags("CFSET"); len(tags) != 2 || tags[1].Start != strings.LastIndex(src, "<cfset") {
		t.Fatalf("subsequent single-name lookup returned %v", tags)
	}
}

func TestSQLArrayExpressions(t *testing.T) {
	for _, src := range []string{
		`<cfquery name="q">SELECT ARRAY[[1,2],[3,4]]; -- note</cfquery>`,
		`<cfscript>queryExecute("SELECT array [1 /* note */, 2];");</cfscript>`,
		`<cfquery name="q">SELECT ARRAY['a]', '[b'], [myArray]];--name]; -- note</cfquery>`,
	} {
		got := analyzeQuerySyntax(&FileContext{Content: []byte(src)})

		end := strings.LastIndex(src, "; -- note")
		if end < 0 {
			end = strings.Index(src, `;"`)
		}

		if len(got.semicolons) != 1 || got.semicolons[0] != end || len(got.comments) != 1 || got.comments[0].offset != strings.Index(src, "note")-3 {
			t.Errorf("%s: unexpected SQL findings %+v", src, got)
		}
	}
}
