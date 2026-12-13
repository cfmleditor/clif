package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/parser"
)

func TestProducerSharedReturn(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"wheels/engineAdapters/Base.cfc": `component { function supported(){} }`,
		"Dispatch.cfc": `component {
    function adapter(){
      if (structKeyExists(application,"wheels")) {return application.wheels.engineAdapter;}
      if (structKeyExists(application,"$wheels")) {return application.$wheels.engineAdapter;}
      throw(message="missing");
    }
    function uncertain(flag){
      if(arguments.flag){return application.wheels.engineAdapter;}
      return application.other;
    }
    function dispatch(){
      adapter().supported();
      adapter().typo();
      uncertain(now()).typo();
    }
  }`,
	})

	r := &Resolver{Resolvers: config.ParserResolvers(config.FrameworkResolvers([]string{"wheels"}))}
	got := reasonsWith(t, r, dir, "Dispatch.cfc")
	expectReasons(t, got, map[string]string{
		"adapter.supported": "",
		"uncertain.typo":    "method 'uncertain' has no component return type (chain to 'typo')",
	})

	if !strings.Contains(got["adapter.typo"], "method 'typo' not found in Base") {
		t.Errorf("unchecked member: %v", got)
	}
}

func TestProducerSharedRuleBoundaries(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"One.cfc": `component { function start(){} }`,
		"Two.cfc": `component { function start(){} }`,
		"Caller.cfc": `component {
 function service(){return application.service;}
 function run(){service().start();}
 }`,
	})

	rule := func(component string) parser.Resolver {
		return parser.Resolver{NameOnly: true, Anchored: true, Prefix: "application.service", Matcher: parser.NameSet("application.service"), Resolve: component}
	}
	skipped := []parser.Resolver{rule("One")}
	skipped[0].NoFollow = true
	broad := []parser.Resolver{rule("One")}

	broad[0].NameOnly = false
	for _, tc := range []struct {
		name  string
		rules []parser.Resolver
		ok    bool
	}{
		{"exact", []parser.Resolver{rule("One")}, true},
		{"duplicate", []parser.Resolver{rule("One"), rule("One")}, true},
		{"conflict", []parser.Resolver{rule("One"), rule("Two")}, false},
		{"missing", []parser.Resolver{rule("Missing")}, false},
		{"no follow", skipped, false},
		{"expression", broad, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Resolver{Resolvers: tc.rules}
			got := reasonsWith(t, r, dir, "Caller.cfc")

			want := "method 'service' has no component return type (chain to 'start')"
			if tc.ok {
				want = ""
			}

			expectReasons(t, got, map[string]string{"service.start": want})
		})
	}
}
