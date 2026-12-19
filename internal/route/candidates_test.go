package route

import (
	"slices"
	"testing"
)

func TestSlashSeparatedViewRouteResolvesWithoutDoubleExtension(t *testing.T) {
	if got := Split("users/list"); !slices.Equal(got, []string{"users", "list"}) {
		t.Fatalf("Split(users/list) = %v, want [users list]", got)
	}

	if !Plausible("users/list") {
		t.Error("Plausible(users/list) = false, want true")
	}

	if Plausible("/users/list") {
		t.Error("Plausible(/users/list) = true, want false")
	}

	if Plausible("https://example.com/users") {
		t.Error("Plausible(url) = true, want false")
	}

	r := &Resolver{
		Config: Config{
			Functions: []string{"setView"},
			Views: []ViewRule{
				{Path: "views/${1}/${2}.cfm"},
			},
		},
		Lookups: Lookups{
			FindFile: func(rel string) string {
				if rel == "views/users/list.cfm" {
					return "/ws/views/users/list.cfm"
				}

				return ""
			},
		},
	}

	targets := r.Resolve("users/list")
	if len(targets) != 1 || targets[0].Path != "/ws/views/users/list.cfm" {
		t.Fatalf("Resolve(users/list) = %+v, want /ws/views/users/list.cfm", targets)
	}

	evs := ExpectedViews(&r.Config, "users/lst")
	if len(evs) != 1 || evs[0].RelPath != "views/users/lst.cfm" || evs[0].BaseDir != "views" {
		t.Fatalf("ExpectedViews = %+v, want views/users/lst.cfm in views", evs)
	}
}

func TestScanColdBoxNamedRoutes(t *testing.T) {
	router := `component {
	function configure() {
		route("/users/:id").to("users.show").as("users.profile");
		get("/orders", "orders.index").as("orders.list");
		route(pattern="/about", as="about.page").to("main.about");
	}
}
`

	got := ScanDeclarativeRoutes("/ws/config/Router.cfc", router)

	names := map[string]bool{}

	for _, r := range got {
		if r.Name != "" {
			names[r.Name] = true
		}
	}

	for _, want := range []string{"users.profile", "orders.list", "about.page"} {
		if !names[want] {
			t.Errorf("missing named route %q in %+v", want, got)
		}
	}
}

func TestHasDynamicRulesAndPatternHelpers(t *testing.T) {
	simple := &Config{
		Controllers: []ControllerRule{
			{Component: "handlers.${1}", Method: "${2}"},
			{Component: "handlers.${1}.${2}", Method: "${3}"},
		},
		Views: []ViewRule{
			{Path: "views/${1}/${2}.cfm"},
		},
	}

	if HasDynamicRules(simple) {
		t.Error("HasDynamicRules(simple) = true, want false")
	}

	if p, n, ok := ControllerRulePrefix(simple.Controllers[0]); !ok || p != "handlers." || n != 1 {
		t.Errorf("ControllerRulePrefix[0] = (%q, %d, %v), want (handlers., 1, true)", p, n, ok)
	}

	if p, n, ok := ControllerRulePrefix(simple.Controllers[1]); !ok || p != "handlers." || n != 2 {
		t.Errorf("ControllerRulePrefix[1] = (%q, %d, %v), want (handlers., 2, true)", p, n, ok)
	}

	if p, ext, n, ok := ViewRulePrefix(simple.Views[0]); !ok || p != "views/" || ext != ".cfm" || n != 2 {
		t.Errorf("ViewRulePrefix[0] = (%q, %q, %d, %v), want (views/, .cfm, 2, true)", p, ext, n, ok)
	}

	dynamic := &Config{
		Controllers: []ControllerRule{{Component: "pkg.${1}", Method: "${2+:search}"}},
	}
	if !HasDynamicRules(dynamic) {
		t.Error("HasDynamicRules(:search) = false, want true")
	}

	longest := &Config{
		Views: []ViewRule{{LongestDir: true}},
	}
	if !HasDynamicRules(longest) {
		t.Error("HasDynamicRules(LongestDir) = false, want true")
	}
}
