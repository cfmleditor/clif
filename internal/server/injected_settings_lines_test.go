package server

import "testing"

func TestInjectedModuleSettingsWithoutSemicolons(t *testing.T) {
	src := "component {\n\tproperty name=\"one\" inject=\"coldbox:moduleSettings:first\"\n\tproperty name=\"two\" inject=\"coldbox:moduleSettings:second\"\n}\n"

	for name, want := range map[string]string{"one": "first", "two": "second"} {
		if got := findInjectedModuleSettingsVar(src, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}
