package lint

import (
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

func TestFilesAreClassifiedByExtensionToo(t *testing.T) {
	for _, tc := range []struct {
		path, src string
		script    bool
	}{
		{"a.cfm", "<p>location(url.x)</p>", false},
		{"a.cfm", "<cfset x = 1>", false},
		{"a.cfc", "component {}", true},
		{"a.cfc", "<cfcomponent></cfcomponent>", false},
		{"a.cfs", `x = "<cfoutput>";`, true},
	} {
		fc := &FileContext{Path: tc.path, Content: []byte(tc.src)}
		if got := fc.IsScript(); got != tc.script {
			t.Errorf("%s %q: IsScript = %v, want %v", tc.path, tc.src, got, tc.script)
		}
	}
}

func TestRegionsAtCountsFromTheFileStart(t *testing.T) {
	body := "<cfset a = 1><cfscript>b = 2;</cfscript>"

	for _, r := range regionsAt(body, 100) {
		if r.Kind == parser.RegionScript && body[r.Offset-100:r.Offset-100+len(r.Text)] != r.Text {
			t.Errorf("offset %d does not hold the region %q", r.Offset, r.Text)
		}
	}
}
