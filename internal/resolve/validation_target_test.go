package resolve

import "testing"

// TestAValidationUDFsTargetIsTheComponent: cbvalidation calls a `udf`
// constraint with the value and the object being validated, which is the
// component whose this.constraints holds it, or one extending it.
func TestAValidationUDFsTargetIsTheComponent(t *testing.T) {
	const missing = "method 'nope' not found in "

	for name, c := range map[string]struct {
		constraints string
		want        map[string]string
	}{
		"function": {
			`{ "slug" : { required : true, udf : function( value, target ){ return arguments.target.nope() && arguments.target.own() && target.subs(); } } }`,
			map[string]string{"arguments.target.nope": missing + "Sub|Item", "arguments.target.own": "", "target.subs": ""},
		},
		"arrow":         {`{ slug = { "udf" = ( value, target ) => target.nope() } }`, map[string]string{"target.nope": missing + "Sub|Item"}},
		"the value":     {`{ slug : { udf : ( value, target ) => value.nope() } }`, map[string]string{"value.nope": "variable 'value' has no component ref"}},
		"another key":   {`{ slug : { other : ( value, target ) => target.nope() } }`, map[string]string{"target.nope": "variable 'target' has no component ref"}},
		"not a field's": {`{ udf : ( value, target ) => target.nope() }`, map[string]string{"target.nope": "variable 'target' has no component ref"}},
		"nested constraints": {
			`{ address : { constraints : { street : { udf : ( value, target ) => target.nope() } } } }`,
			map[string]string{"target.nope": "variable 'target' has no component ref"},
		},
		"a call's callback": {
			`{ slug : { udf : wrap( ( value, target ) => target.nope() ) } }`,
			map[string]string{"target.nope": "variable 'target' has no component ref"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"Item.cfc": "component {\n\tthis.constraints = " + c.constraints + ";\n\tfunction own(){}\n}",
				"Sub.cfc":  `component extends="Item" { function subs(){} }`,
			})
			expectReasons(t, reasonsIn(t, dir, "Item.cfc"), c.want)
		})
	}

	t.Run("another struct", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"Item.cfc": `component { this.rules = { slug : { udf : ( value, target ) => target.nope() } }; }`})
		expectReasons(t, reasonsIn(t, dir, "Item.cfc"), map[string]string{"target.nope": "variable 'target' has no component ref"})
	})
}
