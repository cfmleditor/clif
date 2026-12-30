package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/parser"
)

func TestFrameworkDependencies(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"ioc.cfc": `component {
 variables._di1_version="4";
 function setParent(parent){ variables.parent=parent; }
 function containsBean(name){return variables.parent.containsBean(name);}
 function check(){variables.parent.typo();}
 }`,
		"Provider.cfc": `component implements="wheels.ServiceProviderInterface" {
 function register(required any container){arguments.container.mapInstance("hi").to("Hello"); arguments.container.typo();}
 function other(required any container){arguments.container.unrelated();}
 }`,
		"wheels/Injector.cfc": `component {function mapInstance(name){return this;} function to(path){return this;}}`,
	})
	got := reasonsIn(t, dir, "ioc.cfc")
	expectReasons(t, got, map[string]string{"variables.parent.containsBean": ""})

	// Written in capitals, it is the same file.
	writeFiles(t, dir, map[string]string{"upper/ioc.cfc": `component {
 VARIABLES._di1_version="4";
 function setParent(parent){ VARIABLES.parent=parent; }
 function containsBean(name){return VARIABLES.parent.containsBean(name);}
 }`})
	expectReasons(t, reasonsIn(t, dir, "upper/ioc.cfc"), map[string]string{"VARIABLES.parent.containsBean": ""})

	if got["variables.parent.typo"] == "" {
		t.Fatal(got)
	}

	got = reasonsIn(t, dir, "Provider.cfc")
	expectReasons(t, got, map[string]string{"arguments.container.mapInstance": ""})

	if !strings.Contains(got["arguments.container.typo"], "not found") || !strings.Contains(got["arguments.container.unrelated"], "no component ref") {
		t.Fatal(got)
	}
}

func TestCommandBoxShellInjection(t *testing.T) {
	cfg := &config.Resolved{Frameworks: []string{"commandbox"}}
	s := SettingsFromConfig(cfg, nil)

	attrs := map[string]string{"inject": "shell"}
	if got := parser.ResolveProperty(attrs, s.PropertyResolvers); got != "commandbox.system.Shell" {
		t.Fatal(got)
	}

	cfg.Frameworks = nil
	if got := parser.ResolveProperty(attrs, SettingsFromConfig(cfg, nil).PropertyResolvers); got != "" {
		t.Fatal(got)
	}
}
