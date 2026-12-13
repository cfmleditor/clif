package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

func TestReachingBeanLiteral(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		ok                  bool
	}{
		{"local", `var id="customer";`, "", true},
		{"inside callback", `visit(function(){id="customer";`, "});", true},
		{"same scope nested use", `id="customer"; if(enabled){`, "}", true},
		{"later", "", `id="customer";`, false},
		{"sibling", `visit(function(){id="customer";});visit(function(){`, "});", false},
		{"conditional", `if(enabled){id="customer";}`, "", false},
		{"unbraced conditional", `if(enabled) id="customer";`, "", false},
		{"callback capture", `id="customer"; visit(function(){`, "});", false},
		{"compound", `id="customer";id&=suffix;`, "", false},
		{"local declaration", `id="customer"; var id;`, "", false},
		{"shadowed", `id="customer"; visit(function(id){`, "});", false},
		{"loop", `id="customer"; for(id in rows){`, "}", false},
		{"changed", `id="customer";id=runtime;`, "", false},
		{"computed", `id="customer"&suffix;`, "", false},
		{"unregistered", `id="CustomerBean";`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"Factory.cfc":      `component {function getBean(name){} }`,
				"CustomerBean.cfc": `component {function save(){}}`,
				"Page.cfc": `component {function run(){var factory=new Factory();` + tc.before + `
 factory.getBean(id).save();
 factory.getBean(id).typo();
 ` + tc.after + `}}`,
			})

			r := &Resolver{Resolvers: []parser.Resolver{{Matcher: &parser.LiteralCall{Func: "getBean", Form: parser.IDLiteral, Literal: "customer"}, Prefix: "getBean", Resolve: "CustomerBean"}}}

			got := reasonsWith(t, r, dir, "Page.cfc")
			if !tc.ok {
				if !strings.Contains(got["factory.getBean.save"], "no component return type") {
					t.Fatal(got)
				}

				return
			}

			expectReasons(t, got, map[string]string{"factory.getBean.save": ""})

			if !strings.Contains(got["factory.getBean.typo"], "not found in CustomerBean") {
				t.Fatal(got)
			}
		})
	}
}
