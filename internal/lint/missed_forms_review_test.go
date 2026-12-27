package lint

import (
	"slices"
	"strings"
	"testing"
)

// TestAMistakeIsReportedInEveryForm: a rule looked for its mistake in some of
// the places CFML code is written, and missed it in the others.
func TestAMistakeIsReportedInEveryForm(t *testing.T) {
	inExpression := []struct{ name, file, before, after string }{
		{"cfset", "a.cfm", `<cfset v = `, `>`},
		{"cfif", "a.cfm", `<cfif `, ` eq 2>x</cfif>`},
		{"cfreturn", "a.cfc", `<cfcomponent><cffunction name="f"><cfreturn `, `></cffunction></cfcomponent>`},
		{"text", "a.cfm", `<cfoutput>#`, `#</cfoutput>`},
		{"a query's text", "a.cfm", `<cfquery name="q">select #`, `#</cfquery>`},
		{"a tag's attribute", "a.cfm", `<cfparam name="v" default="#`, `#">`},
		{"script", "a.cfc", "component {\n\tfunction f(a1) { return ", "; }\n}\n"},
		{"a script string", "a.cfc", "component {\n\tfunction f(a1) { return \"x #", "# y\"; }\n}\n"},
		{"an arrow function", "a.cfc", "component {\n\tfunction f(a1) { return a1.map((x) => ", "); }\n}\n"},
	}

	for _, tt := range []struct{ code, expr string }{
		{"AVOID_USING_ISDATE", `isDate(a1)`},
		{"AVOID_USING_STRUCTNEW", `structNew()`},
		{"QUERYPARAM_REQ", `queryExecute("select id from t where a = #a1#")`},
		{"SQL_SELECT_STAR", `queryExecute("select * from t")`},
		{"PATH_TRAVERSAL_FILE_OP", `fileRead(form.x)`},
		{"UNSAFE_XML_PARSE", `xmlParse(form.x)`},
		{"UNSAFE_DYNAMIC_EVAL", `evaluate(form.x)`},
		{"WEAK_CRYPTO_HASH", `hash(a1, "MD5")`},
	} {
		for _, in := range inExpression {
			// The query around it is read for a star of its own.
			if tt.code == "SQL_SELECT_STAR" && in.name == "a query's text" {
				continue
			}

			t.Run(tt.code+" in "+in.name, func(t *testing.T) {
				src := in.before + tt.expr + in.after
				if got := runNativeRuleIssues(t, in.file, tt.code, src); len(got) != 1 {
					t.Errorf("got %d findings, want 1\n%s\n%+v", len(got), src, got)
				}
			})
		}
	}

	script := func(body string) string { return "component {\n\tfunction f(a1) {\n\t\t" + body + "\n\t}\n}\n" }

	for _, tt := range []struct {
		code, src string
		want      int
	}{
		// Tags written in script.
		{"COMMAND_INJECTION_CFEXECUTE", `cfexecute(name = form.x);`, 1},
		{"COMMAND_INJECTION_CFEXECUTE", `execute name=form.x;`, 1},
		{"COMMAND_INJECTION_CFEXECUTE", `execute name="ls" arguments="-l";`, 0},
		{"OPEN_REDIRECT_CFLOCATION", `cflocation(url = form.x);`, 1},
		{"OPEN_REDIRECT_CFLOCATION", `location url="#form.x#" addtoken=false;`, 1},
		{"OPEN_REDIRECT_CFLOCATION", "location url=form.x\n\t\tfoo(1);", 1},
		{"OPEN_REDIRECT_CFLOCATION", "location url=\"/x\"\n\t\tfoo(form.x);", 0},
		{"OPEN_REDIRECT_CFLOCATION", `var location = form.x; location = form.y;`, 0},
		{"INSECURE_COOKIE", `cfcookie(name = "a", value = "b");`, 3},
		{"INSECURE_COOKIE", `cookie name="a" value="b";`, 3},
		{"INSECURE_COOKIE", `cookie name="a" value="b" httponly=false secure=true samesite="lax";`, 1},
		{"INSECURE_COOKIE", `cookie name="a" value="b" httponly=true secure=true samesite="lax";`, 0},
		{"INSECURE_COOKIE", `cfcookie(name = "a", expires = now());`, 0},
		{"INSECURE_COOKIE", `cfcookie(argumentCollection = a1);`, 0},
		{"PATH_TRAVERSAL_FILE_OP", `cfinclude(template = form.x);`, 1},
		{"PATH_TRAVERSAL_FILE_OP", `file action="delete" file="/tmp/#url.f#";`, 1},
		{"PATH_TRAVERSAL_FILE_OP", `cfcontent(file = url.f);`, 1},
		{"PATH_TRAVERSAL_FILE_OP", `directory action="list" directory=url.d name="local.q";`, 1},
		{"PATH_TRAVERSAL_FILE_OP", `file action="read" file="#getFileFromPath(form.x)#" variable="local.z";`, 0},
		{"UNSAFE_DYNAMIC_EVAL", `cfmodule(template = url.t);`, 1},
		{"SSRF_CFHTTP", `http url="#form.host#" result="local.r" { }`, 1},
		{"SSRF_CFHTTP", `cfhttp(url = form.host);`, 1},
		{"SSRF_CFHTTP", `http result="local.r" url=a1 { foo(form.host); }`, 0},
		{"HARDCODED_SECRET", `ldap action="query" password="s3cr3tVal9" name="local.a";`, 1},
		{"INSECURE_FILE_UPLOAD", `cffile(action = "upload", destination = "/tmp");`, 1},

		// Untrusted scopes read by a key.
		{"XSS_UNESCAPED_OUTPUT", `writeOutput(form["x"]);`, 1},
		{"XSS_UNESCAPED_OUTPUT", `writeOutput(url[ a1 ]);`, 1},
		{"XSS_UNESCAPED_OUTPUT", `writeOutput(cgi["http_referer"]);`, 1},
		{"XSS_UNESCAPED_OUTPUT", `var x = form["x"]; writeOutput(x);`, 1},
		{"XSS_UNESCAPED_OUTPUT", `echo(url.x);`, 1},
		{"XSS_UNESCAPED_OUTPUT", `writeOutput(encodeForHTML(form["x"]));`, 0},
		{"XSS_UNESCAPED_OUTPUT", `writeOutput(cgi["server_name"]);`, 0},
		{"XSS_UNESCAPED_OUTPUT", `writeOutput(a1.form["x"]);`, 0},
		{"XSS_UNESCAPED_OUTPUT", `writeOutput("the form[ x ] text");`, 0},

		// SQL given by name, or joined.
		{"QUERYPARAM_REQ", `queryExecute(sql = "select id from t where a = '#a1#'");`, 1},
		{"QUERYPARAM_REQ", `queryExecute(params = [ 1, 2 ], sql = "select id from t where a = '#a1#'");`, 1},
		{"QUERYPARAM_REQ", `queryExecute("select id from t where a = " & a1);`, 1},
		{"QUERYPARAM_REQ", `queryExecute(("select id " & "from t") & " where a = " & (a1));`, 1},
		{"QUERYPARAM_REQ", `queryExecute("select id from t" & " where a = :a", { a : a1 });`, 0},
		{"QUERYPARAM_REQ", `queryExecute("select id from t where a = " & val(a1));`, 0},
		{"QUERYPARAM_REQ", `queryExecute(options = { x : "#a1#" }, sql = "select id from t");`, 0},
		{"QUERYPARAM_REQ", `queryExecute(a1);`, 0},
		{"SQL_SELECT_STAR", `queryExecute(sql = "select * from t");`, 1},

		// Secrets given to a key or an argument.
		{"HARDCODED_SECRET", `var ds = { username : "a", password : "s3cr3tVal9" };`, 1},
		{"HARDCODED_SECRET", `var ds = { "password" = 's3cr3tVal9' };`, 1},
		{"HARDCODED_SECRET", `cfhttp(url = "https://a.b", password = "s3cr3tVal9");`, 1},
		{"HARDCODED_SECRET", `connect(user = "a", password = "s3cr3tVal9");`, 1},
		{"HARDCODED_SECRET", `var msg = { password : "Please enter a password" };`, 0},
		{"HARDCODED_SECRET", `var ds = { password : "${DB_PASSWORD}", secret : "@secret@", apiKey : a1 };`, 0},
	} {
		t.Run(tt.code+" "+tt.src, func(t *testing.T) {
			if got := runNativeRuleIssues(t, "a.cfc", tt.code, script(tt.src)); len(got) != tt.want {
				t.Errorf("got %d findings, want %d\n%s\n%+v", len(got), tt.want, tt.src, got)
			}
		})
	}
}

// TestTheSQLOfACallKeepsItsPlace: each part of the SQL is reported on where it
// is in the file.
func TestTheSQLOfACallKeepsItsPlace(t *testing.T) {
	src := `component { function f() { queryExecute( options = { sql : "no" }, sql = ( "select a " & x ) & 'from t' ); } }`

	fc := &FileContext{Path: "a.cfc", Content: []byte(src)}
	defer fc.Close()

	calls := fc.CodeCalls()

	at := slices.IndexFunc(calls, func(c CodeCall) bool { return c.Name == "queryExecute" })
	if at < 0 {
		t.Fatalf("no call found: %+v", calls)
	}

	var got []string

	for _, p := range sqlOperands(&calls[at]) {
		if src[p.offset:p.offset+len(p.text)] != p.text {
			t.Errorf("%q is not at %d", p.text, p.offset)
		}

		got = append(got, p.text)
	}

	if want := []string{`"select a "`, "x", "'from t'"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestACallIsReportedOnce: a call in a string is reached through the string,
// the tag it is in and the text around that tag.
func TestACallIsReportedOnce(t *testing.T) {
	for _, src := range []string{
		`<cfset a = "#CALL#">`,
		`<cfif trim("#CALL#") eq 1>x</cfif>`,
		`<cfparam name="c" default="#CALL#">`,
		`#trim("#CALL#")#`,
		`<cfset a = iif("b > c", "#CALL#")>`,
		`<cfquery name="q">select id from t where a = <cfqueryparam value="#CALL#"></cfquery>`,
	} {
		for code, call := range map[string]string{
			"AVOID_USING_ISDATE": `isDate(b)`,
			"WEAK_CRYPTO_HASH":   `hash(b, 'md5')`,
		} {
			for _, text := range []string{src, "<cfoutput>" + src + "</cfoutput>"} {
				text = strings.ReplaceAll(text, "CALL", call)
				// Outside <cfoutput> this is plain text.
				if text[0] == '#' {
					continue
				}

				if got := runNativeRuleIssues(t, "a.cfm", code, text); len(got) != 1 {
					t.Errorf("%s: got %d findings, want 1\n%s", code, len(got), text)
				}
			}
		}
	}
}
