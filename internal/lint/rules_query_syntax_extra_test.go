package lint

import (
	"slices"
	"testing"
)

func TestSQLAllowedKeyword(t *testing.T) {
	src := `<cfquery name="q1" datasource="dsn">
	DECLARE @a int = 1;
	SELECT @a AS a
</cfquery>
<cfquery name="q2" datasource="dsn">
	SET NOCOUNT ON;
	INSERT INTO t (a) VALUES (1)
</cfquery>
<cfquery name="q3" datasource="dsn">
	IF EXISTS (SELECT 1) SELECT 1 ELSE SELECT 2
</cfquery>
<cfquery name="q4" datasource="dsn">
	SELECT 1;
	MERGE t USING s ON t.id = s.id WHEN NOT MATCHED THEN INSERT (id) VALUES (s.id);
	TRUNCATE TABLE temp_t;
	BEGIN TRANSACTION; COMMIT TRANSACTION
</cfquery>
<cfquery name="q5" datasource="dsn">
	<!--- accepted standard forms --->
	SELECT 1 AS a;
	INSERT INTO t (a) VALUES (1);
	UPDATE t SET a = 1 WHERE b = 2;
	DELETE FROM t WHERE 1 = 0;
	WITH cte AS (SELECT 1 AS a) SELECT a FROM cte;
	(SELECT 1 AS a) UNION ALL (SELECT 2);
	EXEC dbo.my_proc;
	{call dbo.my_proc()};
	#dynamicSQL#
</cfquery>
<cfquery name="q6" datasource="dsn">
	<cfif flag>UNION ALL</cfif>
	SELECT 1
</cfquery>
<cfquery name="q7" dbtype="query">
	DECLARE @x int = 1
</cfquery>
<cfscript>
	queryExecute("SELECT 1; BULK INSERT t FROM 'x'");
</cfscript>
`

	issues := runNativeRuleIssues(t, "allowed.cfm", "SQL_ALLOWED_KEYWORD", src)

	type hit struct {
		line int
		kw   string
	}

	var got []hit

	for i := range issues {
		for j := range issues[i].Locations {
			loc := issues[i].Locations[j]
			got = append(got, hit{line: loc.Line, kw: loc.Variable})
		}
	}

	want := []hit{
		{line: 2, kw: "declare"},
		{line: 6, kw: "set"},
		{line: 10, kw: "if"},
		{line: 14, kw: "merge"},
		{line: 15, kw: "truncate"},
		{line: 16, kw: "begin"},
		{line: 16, kw: "commit"},
		{line: 38, kw: "bulk"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("SQL_ALLOWED_KEYWORD hits = %+v, want %+v", got, want)
	}
}

func TestSQLMutationWithoutWhere(t *testing.T) {
	src := `<cfquery name="q1" datasource="dsn">
	UPDATE users SET active = 0
</cfquery>
<cfquery name="q2" datasource="dsn">
	DELETE FROM audit_log
</cfquery>
<cfquery name="q3" datasource="dsn">
	UPDATE users SET name = (SELECT name FROM other WHERE id = 1)
</cfquery>
<cfquery name="q4" datasource="dsn">
	UPDATE users SET active = 0 WHERE id = <cfqueryparam value="#id#" cfsqltype="cf_sql_integer">
</cfquery>
<cfquery name="q5" datasource="dsn">
	DELETE FROM audit_log
	<cfif hasCutoff>WHERE created_at < <cfqueryparam value="#cutoff#" cfsqltype="cf_sql_timestamp"></cfif>
</cfquery>
<cfquery name="q6" datasource="dsn">
	CREATE TABLE t (id INT, parent_id INT REFERENCES p(id) ON DELETE CASCADE)
</cfquery>
<cfscript>
	queryExecute("DELETE FROM sessions");
	queryExecute("UPDATE users SET active = 1 WHERE id = :id", { id: 1 });
</cfscript>
`

	issues := runNativeRuleIssues(t, "mutations.cfm", "SQL_MUTATION_WITHOUT_WHERE", src)

	type hit struct {
		line int
		kw   string
	}

	var got []hit

	for i := range issues {
		for j := range issues[i].Locations {
			loc := issues[i].Locations[j]
			got = append(got, hit{line: loc.Line, kw: loc.Variable})
		}
	}

	want := []hit{
		{line: 2, kw: "UPDATE"},
		{line: 5, kw: "DELETE"},
		{line: 8, kw: "UPDATE"},
		{line: 21, kw: "DELETE"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("SQL_MUTATION_WITHOUT_WHERE hits = %+v, want %+v", got, want)
	}
}

func TestSQLNolockHint(t *testing.T) {
	src := `<cfquery name="q1" datasource="dsn">
	SELECT u.id
	FROM users u WITH (NOLOCK)
	INNER JOIN orders o (NOLOCK) ON o.user_id = u.id
	LEFT JOIN items i WITH (READUNCOMMITTED, NOLOCK) ON i.order_id = o.id
</cfquery>
<cfquery name="q2" datasource="dsn">
	<!--- WITH (NOLOCK) --->
	SELECT nolock, 'WITH (NOLOCK)' AS txt, [NOLOCK] AS col
	FROM settings
	WHERE nolock = 1
</cfquery>
<cfscript>
	queryExecute("SELECT id FROM users WITH(nolock)");
</cfscript>
`

	issues := runNativeRuleIssues(t, "nolock.cfm", "SQL_NOLOCK_HINT", src)

	var lines []int

	for i := range issues {
		for j := range issues[i].Locations {
			lines = append(lines, issues[i].Locations[j].Line)
		}
	}

	want := []int{3, 4, 5, 14}
	if !slices.Equal(lines, want) {
		t.Errorf("SQL_NOLOCK_HINT lines = %v, want %v", lines, want)
	}
}
