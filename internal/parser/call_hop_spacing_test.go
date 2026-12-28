package parser

import "testing"

// A call in a chain is matched however it is spaced or commented: ColdBox's
// getRequestService( ).getContext() was dynamic where getRequestService() was
// the service.
func TestACallHopIsMatchedHoweverItIsSpaced(t *testing.T) {
	rules := []Resolver{
		{Match: "getSvc()", Resolve: "app.Svc", Prefix: "getSvc"},
		{Match: `getBean("$1")`, Resolve: "$1", Prefix: "getBean"},
		{Match: `padded( "$1" )`, Resolve: "$1", Prefix: "padded"},
	}

	for expr, want := range map[string]string{
		"getSvc()":                     "app.Svc",
		"getSvc( )":                    "app.Svc",
		"getSvc( /* none */ )":         "app.Svc",
		"getSvc(\n\t// none\n\t)":      "app.Svc",
		`getBean("a")`:                 "a",
		`getBean( "a" )`:               "a",
		`getBean( /* the one */ "a" )`: "a",
		`getBean( <!--- x ---> 'a' )`:  "a",
		`padded( "a" )`:                "a",
		`getSvc( "a" )`:                "",
		"getSvc":                       "",
		"getSvc(":                      "",
		"":                             "",
	} {
		if got := ResolveCallHop(expr, rules); got != want {
			t.Errorf("%q: got %q, want %q", expr, got, want)
		}
	}
}
