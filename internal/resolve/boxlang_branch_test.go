package resolve

import (
	"strings"
	"testing"
)

func TestBoxLangBranch(t *testing.T) {
	for _, tc := range []struct {
		expr, key string
		want      bool
	}{
		{`var x=server.keyExists("boxlang") ? getClassMetadata(value) : getComponentMetadata(value);`, "getClassMetadata", true},
		{`var x=!server.keyExists("boxlang") ? getClassMetadata(value) : other();`, "getClassMetadata", false},
		{`var x=server.keyExists("boxlang") ? other() : getClassMetadata(value);`, "getClassMetadata", false},
		{`if(server.keyExists('boxlang')){return toBase64(objectSerialize(value));}`, "objectSerialize", true},
		{`if(server.keyExists('boxlang')){return ORMGetHibernateVersion();}`, "ORMGetHibernateVersion", true},
		{`if(server.keyExists('other')){return ORMGetHibernateVersion();}`, "ORMGetHibernateVersion", false},
		{`if(server.keyExists('other')){return objectDeserialize(value);}`, "objectDeserialize", false},
		{`if(variables.IS_BOXLANG && isRange(value)){return true;}`, "isRange", true},
		{`variables.IS_BOXLANG=true; if(variables.IS_BOXLANG && isBoxSet(value)){return true;}`, "isBoxSet", false},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"Caller.cfc": `component {
 variables.IS_BOXLANG=server.keyExists("boxlang");
 function run(value){
 ` + tc.expr + `
 }
 }`})

		got := reasonsIn(t, dir, "Caller.cfc")
		if reason, ok := got[tc.key]; !ok || (reason == "") != tc.want {
			t.Errorf("%s: %v", tc.expr, got)
		}
	}
}

func TestBoxLangAssertion(t *testing.T) {
	const src = `component {
 function fail(message){throw(type="TestBox.AssertionFailed",message=message)}
 function isThisASet(target){return isInstanceOf(arguments.target,"BoxSet")}
 function isASet(actual,message){if(!isThisASet(arguments.actual)){fail(arguments.message)}}
 function compare(actual,message){
 if(!isInstanceOf(arguments.actual,"Range")){fail(arguments.message)}
 arguments.actual.clamp(1);
 arguments.actual.clampp(1);
 }
 function sets(actual,message){
 isASet(arguments.actual,arguments.message)
 arguments.actual.union([]);
 }
 }`

	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"", "", true},
		{"TestBox.AssertionFailed", "Other", false},
		{"arguments.actual.clamp(1)", "arguments.actual=other;arguments.actual.clamp(1)", false},
	} {
		dir := t.TempDir()

		const file = "testbox/system/Assertion.cfc"
		writeFiles(t, dir, map[string]string{file: strings.Replace(src, tc.from, tc.to, 1)})

		got := reasonsIn(t, dir, file)
		if reason, ok := got["arguments.actual.clamp"]; !ok || (reason == "") != tc.want || got["arguments.actual.clampp"] == "" {
			t.Errorf("%s: %v", tc.from, got)
		}

		if tc.want {
			expectReasons(t, got, map[string]string{"arguments.actual.union": ""})
		}
	}
}
