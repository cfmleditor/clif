package parser

import (
	"os"
	"path/filepath"
	"testing"
)

// A mapping's value is read whatever comments stand in it, and when it is a
// string with the path in #...#, as older code writes it.
func TestAMappingIsReadHoweverItsValueIsWritten(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		body string
		want bool
	}{
		"a comment inside the value":         {`component { root = getDirectoryFromPath( getCurrentTemplatePath() ); this.mappings["/zz"] = root & /* it's here */ "lib"; }`, true},
		"a comment after a tag's value":      {`<cfcomponent><cfset this.mappings["/zz"] = expandPath("./lib") <!--- it's here --->></cfcomponent>`, true},
		"a call in a string":                 {`component { this.mappings["/zz"] = "#expandPath("./lib")#"; }`, true},
		"a call in a string, then text":      {`component { this.mappings["/zz"] = "#getDirectoryFromPath(getCurrentTemplatePath())#lib"; }`, true},
		"a variable in a string":             {`component { this.root = getDirectoryFromPath(getCurrentTemplatePath()); this.mappings = { "/zz" = "#THIS.root#lib" }; }`, true},
		"a string holding what no one knows": {`component { this.mappings["/zz"] = "#url.root#lib"; }`, false},
		"a # that is not closed":             {`component { this.mappings["/zz"] = "#lib"; }`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			file := filepath.Join(dir, "Application.cfc")

			if err := os.WriteFile(file, []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}

			got, ok := MappingSources(file, nil, os.ReadFile)["zz"]
			if ok != tt.want || ok && got != filepath.Join(dir, "lib") {
				t.Errorf("mapping %q, %v; want found %v", got, ok, tt.want)
			}
		})
	}
}
