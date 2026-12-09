package config

import (
	"testing"

	"github.com/cfmleditor/clif/internal/route"
)

func TestFrameworkRoutes_DefaultPresets(t *testing.T) {
	for _, fw := range []string{"coldbox", "fw1", "wheels"} {
		cfg := Resolve(&JSON{Frameworks: []string{fw}}, t.TempDir())
		if !cfg.Routes.Enabled() {
			t.Errorf("framework %q: expected default routes to be enabled", fw)
		}

		if len(cfg.Routes.Controllers) == 0 || len(cfg.Routes.Views) == 0 {
			t.Errorf("framework %q: expected controller and view rules, got %+v", fw, cfg.Routes)
		}
	}
}

func TestFrameworkRoutes_ExplicitRoutesOverridePreset(t *testing.T) {
	explicit := route.Config{
		QueryParams: []string{"custom"},
		Controllers: []route.ControllerRule{{Component: "app.${1}", Method: "${2}"}},
	}
	cfg := Resolve(&JSON{
		Frameworks: []string{"coldbox"},
		Routes:     explicit,
	}, t.TempDir())

	if len(cfg.Routes.QueryParams) != 1 || cfg.Routes.QueryParams[0] != "custom" {
		t.Fatalf("expected explicit routes to override preset, got %+v", cfg.Routes)
	}
}
