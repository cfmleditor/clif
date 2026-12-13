package resolve

import (
	"path/filepath"
	"testing"
)

func TestColdBoxConfigEnvironment(t *testing.T) {
	const (
		app    = `component { function onApplicationStart(){application.cbBootstrap = new coldbox.system.Bootstrap();} }`
		config = `component { function configure(){getSystemSetting("x");getEnv("x");getJavaSystem();getSystemProperty("x");getSystemSettings("x");} }`
	)

	for _, tc := range []struct {
		path, bootstrap string
		checkout, want  bool
	}{
		{"config/ColdBox.cfc", app, false, true},
		{"config/modules/foo.cfc", app, false, true},
		{"config/Other.cfc", app, false, false},
		{"other/modules/foo.cfc", app, false, false},
		{"config/ColdBox.cfc", "component {}", false, false},
		{"config/ColdBox.cfc", app, true, false},
	} {
		dir := t.TempDir()
		files := map[string]string{"Application.cfc": tc.bootstrap, "config/ColdBox.cfc": config, tc.path: config}

		r := &Resolver{}
		if tc.checkout {
			r.Mappings = map[string]string{"coldbox": filepath.Join(dir, "coldbox")}
			files["coldbox/system/web/config/ApplicationLoader.cfc"] = "component {}"
			files["coldbox/system/core/delegates/Env.cfc"] = "component {function getSystemSetting(){}}"
		}

		writeFiles(t, dir, files)

		got := reasonsWith(t, r, dir, tc.path)
		for _, key := range []string{"getSystemSetting", "getEnv", "getJavaSystem", "getSystemProperty", "getSystemSettings"} {
			if why, ok := got[key]; !ok || (why == "") != (tc.want && key != "getSystemSettings") {
				t.Errorf("%s %s: %v", tc.path, key, got)
			}
		}
	}
}
