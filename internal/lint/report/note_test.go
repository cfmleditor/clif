package report

import "testing"

func TestABaselineIgnoresANote(t *testing.T) {
	const plain = "x.f (variable 'x' has no component ref)"

	if got := withoutNote("x.f (variable 'x' has no component ref" + NoteMark + "it is a local variable of run(), not visible here)"); got != plain {
		t.Errorf("withoutNote = %q, want %q", got, plain)
	}

	if got := withoutNote(plain); got != plain {
		t.Errorf("a message with no note changed: %q", got)
	}
}
