package lint

import "testing"

// A comment among a call's arguments or a struct's keys changes nothing a rule
// reads: the argument after it lost its name, and its finding with it.
func TestACommentAmongArgumentsHidesNothing(t *testing.T) {
	query := func(note string) string {
		return "component {\n\tfunction f( id ){\n\t\tqueryExecute( " + note + "sql = \"SELECT a FROM t WHERE id = #arguments.id#\" );\n\t}\n}\n"
	}

	cookie := func(note string) string {
		return "component {\n\tthis.sessionManagement = true;\n\tthis.sessionCookie = { httpOnly = true, " + note + "secure = true, sameSite = \"strict\" };\n}\n"
	}

	// What is safe or constant without the comment stays so with it.
	safe := func(note string) string {
		return "component {\n\tvariables.t = " + note + "\"a\" & " + note + "\"b\" " + note + ";\n\tfunction f(){\n" +
			"\t\tqueryExecute( " + note + "\"SELECT a FROM #variables.t#\" " + note + ");\n\t\tevaluate( " + note + "\"n\" " + note + ");\n\t}\n}\n"
	}

	hash := func(note string) string {
		return "component {\n\tfunction f( a ){\n\t\treturn encrypt( a, key, " + note + "\"AES/ECB/PKCS5Padding\" " + note + ");\n\t}\n}\n"
	}

	for _, note := range []string{"", "// a, b\n", "/* a, b */ ", "// one\n/* two */\n"} {
		if got := runNativeRule(t, "A.cfc", "QUERYPARAM_REQ", query(note)); len(got) != 1 {
			t.Errorf("%q: queryExecute reported %v", note, got)
		}

		if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", cookie(note)); len(got) != 0 {
			t.Errorf("%q: sessionCookie reported %v", note, got)
		}

		if got := runNativeRule(t, "A.cfc", "QUERYPARAM_REQ", safe(note)); len(got) != 0 {
			t.Errorf("%q: a constant in queryExecute reported %v", note, got)
		}

		if got := runSecurityRule(t, "UNSAFE_DYNAMIC_EVAL", "A.cfc", safe(note)); len(got) != 0 {
			t.Errorf("%q: evaluate of a constant reported %v", note, got)
		}

		if got := runSecurityRule(t, "WEAK_ENCRYPTION", "A.cfc", hash(note)); len(got) != 1 {
			t.Errorf("%q: encrypt reported %v", note, got)
		}
	}
}

// A value is what is left without the comments around it, and only those.
func TestCodeTextTakesOffTheCommentsAround(t *testing.T) {
	for src, want := range map[string]string{
		"":                                 "",
		" /* a */ ":                        "",
		"// a":                             "",
		" x /* a */ + y // b":              "x /* a */ + y",
		"<!--- a ---> 'b // c' <!--- --->": "'b // c'",
		"\"http://x\"":                     "\"http://x\"",
		"\"http://x\" // y":                "\"http://x\"",
		"'open // x":                       "'open // x",
		"a / b":                            "a / b",
		"/* open":                          "",
	} {
		if got := codeText(src); got != want {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
}

// A suppression inside a component's comment leaves the comment its hint.
func TestASuppressionInsideAHintCommentKeepsIt(t *testing.T) {
	const src = "<!---\n  What it does.\n<!--- @CFLintIgnore INVALID_EXTENDS_TARGET --->\n---><cfcomponent extends=\"a.B\">\n</cfcomponent>\n"

	if got := runNativeRule(t, "A.cfc", "COMPONENT_HINT_MISSING", src); len(got) != 0 {
		t.Errorf("reported %v", got)
	}
}
