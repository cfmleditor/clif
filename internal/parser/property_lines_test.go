package parser

import (
	"slices"
	"testing"
)

// CFScript needs no ";" after a property. Without one it was read on to the
// next, which took the properties after it, and the functions between, with it.
func TestPropertiesWithoutSemicolons(t *testing.T) {
	src := `component accessors="true" {
	property name="one" inject="x"
	property name="two" type="string" // a comment
	property three
	property string four
	property name="five"
		type="string"
		required
		default="a"

	property
		name="six"
		default="b"

	property array seven
	function f1(){}
	property eight
	public void function f2(){}
	property name="nine" default=true
	string function f3(){}
	property name="ten" type="A"
	this.x = 1
	property name="eleven" default="#now()#"
	variables.y = 2
	property numeric twelve default=0
	remote any function f4(){}
	property name="last"
}
`

	pr := Parse("file:///One.cfc", src)

	var properties []string
	for _, p := range pr.PropertySymbols() {
		properties = append(properties, p.Name)
	}

	want := []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve", "last"}
	if !slices.Equal(properties, want) {
		t.Errorf("properties = %v, want %v", properties, want)
	}

	returns := map[string]string{}

	for i := range pr.Funcs {
		if f := &pr.Funcs[i]; !f.Generated {
			returns[f.Name] = f.ReturnType
		}
	}

	for name, typ := range map[string]string{"f1": "", "f2": "void", "f3": "string", "f4": "any"} {
		if got, ok := returns[name]; !ok || got != typ {
			t.Errorf("%s returns %q (found %v), want %q", name, got, ok, typ)
		}
	}
}

func TestComponentNamesAfterALineWithoutASemicolon(t *testing.T) {
	src := "component {\n\tproperty numeric count default=0\n\tproperty models.User user\n\tthis.x = y\n\tmodels.User function f(){}\n}\n"

	n := 0

	for _, name := range ComponentNames(src) {
		if name.Name == "models.User" {
			n++
		}
	}

	if n != 2 {
		t.Errorf("models.User found %d times, want 2: %+v", n, ComponentNames(src))
	}
}
