package lint

import "testing"

// Setting a key of an argument uses the argument: only a write to the name
// itself conflicts with it. A ColdBox handler sets keys of prc in every action
// (#848), wherever it is and whatever it extends.
func TestSettingAKeyOfAnArgumentIsNoConflict(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]string{
		`prc.title = "Orders";`:             "",
		`rc[ "id" ] = 1;`:                   "",
		`prc.a.b = 1; prc.rows[ 1 ].c = 2;`: "",
		`prc.count++; prc.total += 1;`:      "",
		`param prc.page = 1;`:               "",
		`param name="prc.page" default=1;`:  "",
		`cfquery( name="prc.rows" ) {}`:     "",
		`prc = {};`:                         "prc",
		`prc &= "x";`:                       "prc",
		`var prc = {};`:                     "prc",
		`prc.title = 1; prc = {};`:          "prc",
		`for ( prc in rows ) {}`:            "prc",
		`cfquery( name="prc" ) {}`:          "prc",
	} {
		for _, head := range []string{"component", `component extends="coldbox.system.EventHandler"`} {
			src := head + " {\n\tfunction index( event, rc, prc ) {\n\t\t" + body + "\n\t}\n}\n"
			if got := variablesOf(t, "ARG_VAR_CONFLICT", src); got != want {
				t.Errorf("%s: %q, want %q", body, got, want)
			}
		}
	}

	for tag, want := range map[string]string{
		`<cfset prc.title = "Orders">`:                               "",
		`<cfset prc[ "k" ].x = 1>`:                                   "",
		`<cfquery name="prc.rows" datasource="d">select 1</cfquery>`: "",
		`<cfparam name="prc.page" default="1">`:                      "",
		`<cfset prc = {}>`:                                           "prc",
		`<cfquery name="prc" datasource="d">select 1</cfquery>`:      "prc",
	} {
		src := "<cfcomponent>\n<cffunction name=\"index\">\n<cfargument name=\"prc\">\n" + tag + "\n</cffunction>\n</cfcomponent>\n"
		if got := variablesOf(t, "ARG_VAR_CONFLICT", src); got != want {
			t.Errorf("%s: %q, want %q", tag, got, want)
		}
	}
}
