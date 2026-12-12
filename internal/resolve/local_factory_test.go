package resolve

import (
	"strings"
	"testing"
)

func TestLocalConstructorClosures(t *testing.T) {
	const source = `component {
 function run(){
 describe("items",()=>{
 var $makeItem=(input)=>{
 return new Item(value=input);
 };
 it("uses a factory",()=>{
 var item=$makeItem(1);
 item.ready();
 item.typo();
 });
 });
 }
 }`

	for _, tc := range []struct {
		from, to string
		known    bool
	}{
		{"", "", true},
		{"new Item(value=input)", `createObject("component","Item")`, true},
		{"return new Item(value=input);", "return new Item().other();", false},
		{"return new Item(value=input);", "if(input)return new Item();return other;", false},
		{"var item=", "$makeItem=other;\n var item=", false},
		{"\"uses a factory\",()=>", "\"uses a factory\",($makeItem)=>", false},
		{"it(\"uses a factory\"", "});describe(\"other\",()=>{it(\"uses a factory\"", false},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"Item.cfc": "component {function ready(){}}", "Spec.cfc": strings.Replace(source, tc.from, tc.to, 1)})

		got := reasonsIn(t, dir, "Spec.cfc")
		if reason, ok := got["item.ready"]; !ok || (reason == "") != tc.known || got["item.typo"] == "" {
			t.Errorf("%s: %v", tc.to, got)
		}
	}
}
