package parser

import (
	"strings"
	"testing"
)

func declaredAndCalled(src string) (vars, calls, funcs map[string]bool) {
	pr := ParseWithOptions(testURI, src, &ParseOptions{ExtractCalls: true})
	vars, calls, funcs = map[string]bool{}, map[string]bool{}, map[string]bool{}

	for _, v := range pr.AllVars() {
		vars[v.Name] = true
	}

	sites := pr.AllCalls()
	for i := range sites {
		c := &sites[i]
		calls[strings.ToLower(c.FuncName)] = true
	}

	for i := range pr.Funcs {
		funcs[pr.Funcs[i].Name] = true
	}

	return vars, calls, funcs
}

func TestReviewDestructuringDefaults(t *testing.T) {
	vars, _, _ := declaredAndCalled("component { function f(arr) { var [ { a } = fallbackObj ] = arr; } }")
	if !vars["a"] || vars["fallbackObj"] {
		t.Errorf("declared %v, want a and not the default fallbackObj", vars)
	}

	_, calls, _ := declaredAndCalled("component { function f(opts) { var [ limit = settings.getLimit() ] = opts; var { n = util.getName() } = opts; } }")
	if !calls["getlimit"] || !calls["getname"] {
		t.Errorf("calls %v, want getlimit and getname from the defaults", calls)
	}
}

func TestReviewUnterminatedDestructuringStops(t *testing.T) {
	_, _, funcs := declaredAndCalled("component {\n function a() {\n  var [ x\n }\n function b() {\n  var y = 1;\n }\n}\n")
	if !funcs["b"] {
		t.Errorf("functions %v, want b still found", funcs)
	}

	vars, _, _ := declaredAndCalled("component { function a() { var [ x; other = thing; } }")
	if vars["thing"] {
		t.Errorf("declared %v, want nothing past the ';'", vars)
	}
}
