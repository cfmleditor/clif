package parser

import (
	"reflect"
	"testing"
)

// TestAReparseLeavesNothingOfTheTextBefore reads a component that says
// everything a header can, replaces it with one that says nothing, and holds
// each exported field to a fresh parse. Extends and implements stayed: a base
// deleted in the editor went on offering its functions.
func TestAReparseLeavesNothingOfTheTextBefore(t *testing.T) {
	const plain = "component {\n}\n"

	for name, rich := range map[string]string{
		"script": `component extends="Base" implements="IOne,ITwo" persistent="true" accessors="true" entityname="x" output="false" {
	property name="svc" inject="delegate:Thing" type="any" delegate;
	this.b = 1;
	variables.a = new lib.Thing();
	include "x.cfm";
	function go( required string a ) { var b = new lib.Other(); b.run(); return b; }
	a.run();
}
`,
		"tags": `<cfcomponent extends="Base" implements="IOne" persistent="true" accessors="true">
<cfproperty name="svc" inject="Thing">
<cfset variables.a = createObject("component", "lib.Thing")>
<cffunction name="go"><cfargument name="a"><cfreturn a.run()></cffunction>
</cfcomponent>
`,
		"interface": "interface extends=\"IBase,IOther\" {\n\tfunction go();\n}\n",
	} {
		got := Parse("file:///Thing.cfc", rich)
		got.ApplyFullReplace(plain)

		want := Parse("file:///Thing.cfc", plain)
		want.ApplyFullReplace(plain)

		g, w := reflect.ValueOf(got).Elem(), reflect.ValueOf(want).Elem()

		for i := range g.NumField() {
			f := g.Type().Field(i)
			if !f.IsExported() || f.Type.Kind() == reflect.Func {
				continue
			}

			a, b := g.Field(i), w.Field(i)
			if k := f.Type.Kind(); (k == reflect.Slice || k == reflect.Map) && a.Len() == 0 && b.Len() == 0 {
				continue
			}

			if !reflect.DeepEqual(a.Interface(), b.Interface()) {
				t.Errorf("%s: %s is %+v, a fresh parse has %+v", name, f.Name, a.Interface(), b.Interface())
			}
		}
	}
}
