package resolve

import (
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// TestClosureSyntaxIsRememberedForOneText: the answer kept for a file is for
// its text, so an edit that adds or removes its only closure is seen.
func TestClosureSyntaxIsRememberedForOneText(t *testing.T) {
	r := &Resolver{FS: vfs.OS{}, Index: index.New()}

	for _, step := range []struct {
		text string
		want bool
	}{
		{"x = 1;", false},
		{"x = 1;", false},
		{"x = () => { fn(); };", true},
		{"x = FUNCTION (a) { fn(); };", true},
		{"x = 1;", false},
	} {
		if got := r.mayHoldClosure(&parser.ParseResult{URI: "file:///app/A.cfc", Content: step.text}); got != step.want {
			t.Errorf("%q: %v, want %v", step.text, got, step.want)
		}
	}
}
