package parser

import (
	"strings"
	"testing"
)

func TestReceiverBeforeACall(t *testing.T) {
	for _, c := range []struct{ src, qualifier, signature string }{
		{"svc.¦save( ", "svc", "svc"},
		{"svc?.¦save( ", "svc", "svc"},
		{"a.svc?.¦save( ", "svc", "a.svc"},
		{"get( 1 )?.¦save( ", "~?get( 1 )", "get( 1 )"},
		{"svc\n  .¦save( ", "~", "svc"},
		{"get( 1 )\n  .¦save( ", "~", "get( 1 )"},
		{"\"a\".¦save( ", "~", "~"},
		{"¦save( ", "", ""},
	} {
		at := strings.Index(c.src, "¦")
		text := c.src[:at] + c.src[at+len("¦"):]
		line := strings.Count(text[:at], "\n")
		start := strings.LastIndexByte(text, '\n') + 1

		if got := QualifierBeforeWord(text, line, at-start); got != c.qualifier {
			t.Errorf("QualifierBeforeWord(%q) = %q, want %q", text, got, c.qualifier)
		}

		call := scanSignatureCall(text, len(text), NewScriptScanner(text))
		if call.Name != "save" || call.Qualifier != c.signature {
			t.Errorf("signature call of %q = %q on %q, want save on %q", text, call.Name, call.Qualifier, c.signature)
		}
	}
}
