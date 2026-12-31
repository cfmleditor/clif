package parser

import (
	"slices"
	"testing"
)

// A <cfset> that calls something in a scope gives nothing there a value, so
// it declares no variable; one that sets, counts or appends to it does.
func TestACfsetCallOnAScopeDeclaresNothing(t *testing.T) {
	for code, want := range map[string][]string{
		`variables.save()`:                   nil,
		`variables.save( id = 1 )`:           nil,
		"variables.save\n ( 1 )":             nil,
		`variables.svc.save()`:               nil,
		`variables.svcs[ key( 1 ) ].save()`:  nil,
		`variables.get().name = 1`:           nil,
		`Variables.save() /`:                 nil,
		`variables.save = 1`:                 {"save"},
		`variables.save = run()`:             {"save"},
		`variables.count++`:                  {"count"},
		`variables.total += sum( 1 )`:        {"total"},
		`variables.rows[ find( 1 ) ] = 2`:    {"rows"},
		`variables.rows[ "a]" ].name = f( )`: {"rows"},
	} {
		for scope, vars := range map[string]func(*ParseResult) []string{
			"variables": (*ParseResult).VariablesVars,
			"this":      (*ParseResult).ThisVars,
		} {
			text := scope + code[len("variables"):]
			pr := Parse("file:///a.cfc", "<cfcomponent>\n<cfset "+text+">\n</cfcomponent>")

			if got := vars(pr); !slices.Equal(got, want) {
				t.Errorf("%s: declares %q, want %q", text, got, want)
			}
		}
	}

	for _, scope := range []string{"request", "application", "url", "arguments", "local"} {
		pr := Parse("file:///a.cfm", "<cfset "+scope+".svc.save()>\n<cfset "+scope+".kept = 1>")

		var names []string
		for _, v := range pr.AllVars() {
			names = append(names, v.Name)
		}

		if !slices.Equal(names, []string{"kept"}) {
			t.Errorf("%s: declares %q, want only kept", scope, names)
		}
	}
}
