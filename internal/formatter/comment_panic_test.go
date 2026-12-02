package formatter

import (
	"testing"

	"github.com/cfmleditor/clif/internal/language"
)

func TestShortHTMLCommentsDoNotPanic(t *testing.T) {
	opts := DefaultOptions()
	f := &Formatter{opts: opts}

	for _, raw := range []string{"<!--->", "<!---->", "<!----->"} {
		if got := f.normalizeCFComment(raw, ""); got != raw {
			t.Errorf("normalizeCFComment(%q) = %q, want %q", raw, got, raw)
		}

		if holdsCommentedMarkup(raw) {
			t.Errorf("holdsCommentedMarkup(%q) = true, want false", raw)
		}
	}

	src := "<!----->\n<cfset x = 1>\n"

	tree := language.Parse(language.CFML, []byte(src), nil)
	if tree == nil {
		t.Fatalf("Parse(%q) returned nil", src)
	}
	defer tree.Close()

	out, err := Format([]byte(src), tree, &opts)
	if err != nil {
		t.Fatalf("Format(%q) returned error: %v", src, err)
	}

	if len(out) == 0 {
		t.Fatalf("Format(%q) returned empty output", src)
	}
}
