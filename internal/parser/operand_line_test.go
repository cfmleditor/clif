package parser

import (
	"slices"
	"strings"
	"testing"
)

// CFScript does not need the ";", so a word ending one line's expression says
// nothing about the next: it was read as the return type of a function there,
// or as a script tag whose attribute the next assignment was, which lost every
// variable up to the next ";".
func TestAWordEndingAnExpressionStartsNothing(t *testing.T) {
	for _, value := range []string{
		`this.m[ "/a" ] = one`, `x = true`, `x = a && one`, `x = a & foo.bar`, `x = 2 + one`,
		`x = a ? 1 : one`, `x = a ?: one`, `x = !one`, `x = a and one`, `x = null`,
	} {
		src := "component {\n\t" + value + "\n\tfunction f() {}\n\t" + value + "\n\tfour = 4\n\tfive = 5;\n}\n"

		pr := Parse("file:///One.cfc", src)
		if len(pr.Funcs) != 1 || pr.Funcs[0].ReturnType != "" {
			t.Errorf("%s: functions = %+v, want f with no return type", value, pr.Funcs)
		}

		var names []string
		for _, v := range pr.AllVars() {
			names = append(names, v.Name)
		}

		if !slices.Contains(names, "four") || !slices.Contains(names, "five") {
			t.Errorf("%s: variables = %v, want four and five", value, names)
		}
	}
}

func TestADeclarationAfterALabelOrAComment(t *testing.T) {
	for _, head := range []string{"string\n\t", "models.User ", "/* a = */ string ", "x = 1; string "} {
		pr := Parse("file:///One.cfc", "component {\n\t"+head+"function f() {}\n}\n")
		if len(pr.Funcs) != 1 || pr.Funcs[0].ReturnType == "" {
			t.Errorf("%q: functions = %+v, want a return type", head, pr.Funcs)
		}
	}

	// A script tag after a case label still takes its attributes.
	src := "component { function f() { switch (x) { case 1: location url=\"a\";\n } } }"

	pr := Parse("file:///One.cfc", src)
	for _, v := range pr.AllVars() {
		if strings.EqualFold(v.Name, "url") {
			t.Errorf("the attribute url was declared as a variable")
		}
	}
}
