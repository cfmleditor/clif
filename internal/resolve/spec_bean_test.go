package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

func TestSpecBeanID(t *testing.T) {
	for _, tc := range []struct {
		name, setup, extra, params string
		ok                         bool
	}{
		{"stable", `entityName="content";`, "", "", true},
		{"early return", `if(skip){return;}entityName="content";`, "", "", false},
		{"unregistered", `entityName="Service";`, "", "", false},
		{"conflicting", `entityName="conflict";`, "", "", false},
		{"overridden it", `entityName="content";it=other;`, "", "", false},
		{"conditional", `if(enabled){entityName="content";}`, "", "", false},
		{"reassigned", `entityName="content";`, "entityName=runtime;", "", false},
		{"local", `var entityName="content";`, "", "", false},
		{"shadowed", `entityName="content";`, "", "entityName", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"Service.cfc": `component { function ready(){} }`,
				"Factory.cfc": `component { function getBean(name){} }`,
				"Spec.cfc": `component extends="testbox.system.BaseSpec" {
 function beforeAll(){` + tc.setup + `}
 function run(){
 var f=new Factory();
 f.getBean(entityName).early();
 describe("suite",function(){
 it("other",function(){var it=iterator();});
 it(title="case",body=function(` + tc.params + `){
 ` + tc.extra + `
 f.getBean(entityName).ready();
 f.getBean(entityName).absent();
 });
 });
 }
 }`,
			})

			binding := func(id, target string) parser.Resolver {
				return parser.Resolver{Matcher: &parser.LiteralCall{Func: "getBean", Form: parser.IDLiteral, Literal: id}, Prefix: "getBean", Resolve: target}
			}
			r := &Resolver{Resolvers: []parser.Resolver{binding("content", "Service"), binding("conflict", "Service"), binding("conflict", "Factory")}}

			got := reasonsWith(t, r, dir, "Spec.cfc")
			if !strings.Contains(got["f.getBean.early"], "no component return type") {
				t.Fatal(got)
			}

			if tc.ok {
				expectReasons(t, got, map[string]string{"f.getBean.ready": ""})

				if !strings.Contains(got["f.getBean.absent"], "not found in Service") {
					t.Fatal(got)
				}
			} else if !strings.Contains(got["f.getBean.ready"], "no component return type") {
				t.Fatal(got)
			}
		})
	}
}
