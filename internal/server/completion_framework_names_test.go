package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/path"
)

// A preset's framework that is not in the workspace has its components offered
// where one is named, once each, and no other framework's. "|" is the cursor.
func TestCompletionOffersThePresetFrameworksComponents(t *testing.T) {
	for _, c := range []struct {
		frameworks []string
		code       string
		want       string // a label, "" for no framework's component
	}{
		{[]string{"coldbox"}, "component extends=\"coldbox.system.Event|\" {}", "coldbox.system.EventHandler"},
		{[]string{"coldbox"}, "component {\n\tx = new coldbox.system.|\n}", "coldbox.system.EventHandler"},
		{[]string{"coldbox"}, "component {\n\tx = new Requ|\n}", "coldbox.system.web.context.RequestContext"},
		{[]string{"coldbox"}, "<cfset x = createObject( 'component', 'coldbox.system.web.context.|' )>", "coldbox.system.web.context.RequestContext"},
		{[]string{"wheels"}, "component extends=\"wheels.Mod|\" {}", "wheels.Model"},
		{[]string{"testbox"}, "component extends=\"testbox.system.B|\" {}", "testbox.system.BaseSpec"},
		{[]string{"wheels"}, "component extends=\"com.|\" {}", ""},
		{[]string{"contentbox"}, "component {\n\tx = new cbsecurity.helpers.|\n}", ""},
		{[]string{"testbox"}, "component extends=\"coldbox.|\" {}", ""},
		{nil, "component extends=\"coldbox.|\" {}", ""},
		{nil, "component {\n\tx = new test|\n}", ""},
	} {
		dir := t.TempDir()

		// One of the framework's own, in the workspace.
		spec := filepath.Join(dir, "testbox", "system", "BaseSpec.cfc")
		if len(c.frameworks) > 0 {
			if err := os.MkdirAll(filepath.Dir(spec), 0o750); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(spec, []byte("component {}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		s := newTestServer()
		s.workspaceRoots = []string{dir}
		s.applyConfig(config.Resolve(&config.JSON{Frameworks: c.frameworks}, dir))

		if len(c.frameworks) > 0 {
			openDoc(t, s, path.ToURI(spec), "component {}")
		}

		at := strings.IndexByte(c.code, '|')
		src := c.code[:at] + c.code[at+1:]
		docURI := path.ToURI(filepath.Join(dir, "A.cfc"))
		openDoc(t, s, docURI, src)

		var names []string

		for _, label := range labelsAt(t, s, string(docURI), strings.Count(src[:at], "\n"), at-strings.LastIndexByte(src[:at], '\n')-1) {
			if strings.Contains(label, ".system.") || strings.HasPrefix(label, "wheels.") || strings.Contains(label, "microsoft") || strings.Contains(label, "helpers") {
				names = append(names, label)
			}
		}

		if c.want == "" && len(names) > 0 || c.want != "" && !slices.Contains(names, c.want) {
			t.Errorf("%v %q: offered %q", c.frameworks, c.code, names)
		}

		slices.Sort(names)

		if len(slices.Compact(slices.Clone(names))) != len(names) {
			t.Errorf("%v %q: one twice in %q", c.frameworks, c.code, names)
		}
	}
}
