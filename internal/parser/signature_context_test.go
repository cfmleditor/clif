package parser

import (
	"strings"
	"testing"
)

func TestSignatureCallInMarkup(t *testing.T) {
	for _, c := range []struct{ text, qualifier, name string }{
		{`<p>Don't: #a.f( |1 )#</p>`, "a", "f"},
		{`<script>var x = '#a.f( |1 )#';</script>`, "a", "f"},
		{`<script src="#a.f()##b.g( |1 )#"></script>`, "b", "g"},
		{`<script>var x = "#a#"; f( |1 );</script>`, "", ""}, // JavaScript's
		{`<cfset x = b.g( "#a#", |1 )>`, "b", "g"},
		{`<p>#b.g( "#a#", |1 )#</p>`, "b", "g"},
	} {
		before, after, _ := strings.Cut(c.text, "|")
		text := "\n" + before + after

		got := Parse("file:///p.cfm", text).SignatureCallAt(text, 1, uint32(len(before)))
		if got.Name != c.name || got.Qualifier != c.qualifier {
			t.Errorf("%s: got %q on %q, want %q on %q", c.text, got.Name, got.Qualifier, c.name, c.qualifier)
		}

		if c.name != "" && !strings.HasPrefix(text[got.NameStart:], c.name+"(") {
			t.Errorf("%s: the name was placed at %q", c.text, text[got.NameStart:])
		}
	}
}
