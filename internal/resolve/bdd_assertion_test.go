package resolve

import "testing"

func TestBDDAssertionRegistration(t *testing.T) {
	const (
		register = `if(isStruct(arguments.assertions)){structAppend(this.$assert,arguments.assertions,true);return this;}
var oAssertions="";
if(isSimpleValue(arguments.assertions)){oAssertions=new "#arguments.assertions#"();}
else if(isObject(arguments.assertions)){oAssertions=arguments.assertions;}
else{throw("invalid");}
var methodArray=structKeyArray(oAssertions);
for(var thisMethod in methodArray){this.$assert[thisMethod]=oAssertions[thisMethod];}
return this;`
		setup = `addAssertions("testbox.tests.Checks");`
		body  = `describe("suite",function(){it("spec",function(){$assert.awesome();});});`
	)
	for _, tc := range []struct {
		name, hook, run, extra string
		want                   bool
	}{
		{"registered", setup, body, "", true},
		{"during discovery", setup, `$assert.awesome();`, "", false},
		{"shadowed it", setup, `var it=function(name,cb){cb();};` + body, "", false},
		{"conditional", "if(enabled){" + setup + "}", body, "", false},
		{"private", setup, body, "private", false},
		{"missing", `addAssertions("testbox.tests.Gone");`, body, "", false},
		{"replacement", setup, `variables.$assert={};` + body, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"testbox/system/Assertion.cfc": `component {}`,
				"testbox/system/BaseSpec.cfc":  `component {variables.$assert=this.$assert=new testbox.system.Assertion();function it(){} function describe(){} function addAssertions(required any assertions){` + register + `}}`,
				"testbox/tests/Checks.cfc":     `component {` + tc.extra + ` function awesome(){}}`,
				"Spec.cfc":                     `component extends="testbox.system.BaseSpec" {function beforeAll(){` + tc.hook + `} function run(){` + tc.run + `}}`,
			})
			got := reasonsIn(t, dir, "Spec.cfc")

			reason, ok := got["$assert.awesome"]
			if !ok || (reason == "") != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}
