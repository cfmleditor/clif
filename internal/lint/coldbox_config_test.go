package lint

import (
	"strings"
	"testing"
)

// ColdBox runs a configuration component's configure() and reads the settings
// it made from the component, so they are not variables that lack a var.
func TestColdBoxSettingsNeedNoVar(t *testing.T) {
	t.Parallel()

	src := `component {
	function configure() {
		settings = { a = 1 };
		parentSettings = structNew( "ordered" );
		interceptors = [ // in order
			{ class = "x" }
		];
		cbi18n = /* the module's */ {};
		datasources.main = {};
		total = 1;
		found = getSetting( "x" );
	}
	function development() { settings.a = 2; other = {}; }
}`

	missing := func(file, src string) string {
		var out []string

		issues := runNativeRuleIssues(t, file, "MISSING_VAR", src)
		for i := range issues {
			for j := range issues[i].Locations {
				out = append(out, issues[i].Locations[j].Variable)
			}
		}

		return strings.Join(out, " ")
	}

	for _, file := range []string{"ModuleConfig.cfc", "Coldbox.cfc", "ColdBox.cfc", "WireBox.cfc", "CacheBox.cfc", "LogBox.cfc"} {
		if got := missing(file, src); got != "datasources total found other" {
			t.Errorf("%s: %q", file, got)
		}
	}

	if got := missing("Service.cfc", src); got != "settings parentSettings interceptors cbi18n datasources total found settings other" {
		t.Errorf("Service.cfc: %q", got)
	}

	tags := `<cfcomponent><cffunction name="configure"><cfset settings = { a = 1 }><cfset total = 1></cffunction></cfcomponent>`
	if got := missing("ModuleConfig.cfc", tags); got != "total" {
		t.Errorf("tags: %q", got)
	}
}
