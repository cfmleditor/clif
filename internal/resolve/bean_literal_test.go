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

func TestRegisteredEntityFeedReturn(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Scope.cfc": `component {function getFeed(entityName){return getBean(arguments.entityName).getFeed();}}`,
		"Article.cfc": `component entityName="article" {
 function getFeed(){
 if(getServiceFactory().containsBean(variables.entityName & "Feed")){
 var feed=getBean(variables.entityName & "Feed");
 } else {var feed=getBean("beanFeed");}
 return feed;
 }
 }`,
		"Articles.cfc": `component entityName="article" {function publish(){}}`,
		"Page.cfc": `component {function run(id) {
 var factory=new Scope();
 factory.getFeed("article").publish();
 factory.getFeed("article").typo();
 }}`,
	})

	rule := func(id, comp string) parser.Resolver {
		return parser.Resolver{Matcher: &parser.LiteralCall{Func: "getBean", Form: parser.IDLiteral, Literal: id}, Prefix: "getBean", Resolve: comp}
	}
	r := &Resolver{Resolvers: []parser.Resolver{rule("article", "Article"), rule("articleFeed", "Articles")}}

	got := reasonsWith(t, r, dir, "Page.cfc")
	if reason, ok := got["factory.getFeed.publish"]; !ok || reason != "" {
		t.Fatal(got)
	}

	if !strings.Contains(got["factory.getFeed.typo"], "not found in Articles") {
		t.Fatal(got)
	}

	fd := r.ResolveFunc("Scope", "getFeed", dir)
	if fd == nil {
		t.Fatal("scope method missing")
	}

	for _, expr := range []string{"getFeed(id)", "getFeed('missing')", "getFeed('article',true)"} {
		if ret := r.expressionReturn(fd, expr, dir, "Scope"); ret != "" {
			t.Fatalf("%s: %s", expr, ret)
		}
	}

	r.Resolvers = append(r.Resolvers, rule("articleFeed", "Article"))
	if ret := r.expressionReturn(fd, "getFeed('article')", dir, "Scope"); ret != "" {
		t.Fatalf("conflict returned %s", ret)
	}
}
