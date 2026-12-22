package resolve

import "testing"

// sameLineComponents declares two components with no method in common.
func sameLineComponents(page string) map[string]string {
	return map[string]string{
		"Product.cfc": `component { function onlyProduct(){} }`,
		"Other.cfc":   `component { function onlyOther(){} }`,
		"Page.cfc":    page,
	}
}

// TestExpressionArrowParameterShadows: the parameter of an arrow whose body is
// an expression is the arrow's own, as one with a braced body is. It was read
// as the outer variable of the same name, so its calls were checked against
// that variable's component.
func TestExpressionArrowParameterShadows(t *testing.T) {
	const unknown = "variable 'item' has no component ref"

	for name, c := range map[string]struct {
		body string
		want map[string]string
	}{
		"parenthesised":  {`list.each( ( item ) => item.a() );`, map[string]string{"item.a": unknown}},
		"bare parameter": {`list.each( item => item.a() );`, map[string]string{"item.a": unknown}},
		"typed parameter": {
			`list.each( ( any item, index ) => item.a() );`, map[string]string{"item.a": unknown},
		},
		"assigned, no semicolon": {
			"var f = ( item ) => item.a()\n\t\titem.onlyProduct()\n\t\titem.b()",
			map[string]string{"item.a": unknown, "item.onlyProduct": "", "item.b": "method 'b' not found in Product"},
		},
		"body over lines": {
			"list.each( ( item ) => foo( {}, [ 1, 2 ] )\n\t\t\t&& item.a() );", map[string]string{"item.a": unknown},
		},
		"another parameter": {
			`list.each( ( other ) => item.a() );`, map[string]string{"item.a": "method 'a' not found in Product"},
		},
		"after the arrow": {
			`run( ( item ) => item.a(), item.b() );`,
			map[string]string{"item.a": unknown, "item.b": "method 'b' not found in Product"},
		},
		"nested arrows": {
			`list.each( ( item ) => ( n ) => item.a() ); item.b();`,
			map[string]string{"item.a": unknown, "item.b": "method 'b' not found in Product"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, sameLineComponents("component {\n\tfunction f( list ) {\n\t\tvar item = new Product();\n\t\t"+c.body+"\n\t}\n}"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), c.want)
		})
	}
}

// TestSameLineAssignmentsAreOrdered: of several assignments on one line, a call
// reads the last before it. The first was read whatever came between.
func TestSameLineAssignmentsAreOrdered(t *testing.T) {
	const (
		notProduct = "method 'onlyOther' not found in Product"
		notOther   = "method 'onlyProduct' not found in Other"
	)

	for name, c := range map[string]struct {
		body string
		want map[string]string
	}{
		"call after both":  {`var x = new Product(); x = new Other(); x.onlyOther();`, map[string]string{"x.onlyOther": ""}},
		"wrong after both": {`var x = new Product(); x = new Other(); x.onlyProduct();`, map[string]string{"x.onlyProduct": notOther}},
		"call between":     {`var x = new Product(); x.onlyOther(); x = new Other();`, map[string]string{"x.onlyOther": notProduct}},
		"call before the line's assignment": {
			"var x = new Product();\n\t\tx.onlyProduct(); x = new Other();", map[string]string{"x.onlyProduct": ""},
		},
		"next line": {"var x = new Product(); x = new Other();\n\t\tx.onlyOther();", map[string]string{"x.onlyOther": ""}},
		"either branch": {
			"var x = 1; if ( a ) x = new Product(); else x = new Other();\n\t\tx.onlyOther(); x.onlyProduct(); x.neither();",
			map[string]string{"x.onlyOther": "", "x.onlyProduct": "", "x.neither": "method 'neither' not found in Other|Product"},
		},
		"one assignment": {`var x = new Product(); x.onlyOther();`, map[string]string{"x.onlyOther": notProduct}},
		"forward":        {`x.onlyOther(); x = new Product();`, map[string]string{"x.onlyOther": notProduct}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, sameLineComponents("component {\n\tfunction f( a ) {\n\t\t"+c.body+"\n\t}\n}"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), c.want)
		})
	}
}

// TestSameLineTagAssignmentsAreOrdered is TestSameLineAssignmentsAreOrdered in
// tag syntax.
func TestSameLineTagAssignmentsAreOrdered(t *testing.T) {
	const product, other = `<cfset x = new Product()>`, `<cfset x = new Other()>`

	for name, c := range map[string]struct {
		body string
		want map[string]string
	}{
		"call after both": {product + other + `<cfset x.onlyOther()>`, map[string]string{"x.onlyOther": ""}},
		"call between": {
			product + `<cfset x.onlyOther()>` + other, map[string]string{"x.onlyOther": "method 'onlyOther' not found in Product"},
		},
		"read by its own assignment": {
			product + "\n" + `<cfset x = wrap( x.onlyProduct() )>`, map[string]string{"x.onlyProduct": ""},
		},
		"either branch": {
			`<cfif a>` + product + `<cfelse>` + other + "</cfif>\n<cfset x.onlyOther()><cfset x.neither()>",
			map[string]string{"x.onlyOther": "", "x.neither": "method 'neither' not found in Other|Product"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, sameLineComponents("<cfcomponent>\n<cffunction name=\"f\">\n"+c.body+"\n</cffunction>\n</cfcomponent>"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), c.want)
		})
	}
}
