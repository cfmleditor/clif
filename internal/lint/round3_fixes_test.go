package lint

import "testing"

func TestIsSwitchLabelAfterSemicolonLessCaseWithTernary(t *testing.T) {
	body := `switch (x) {
	case 1:
		y = ok ? 1 : 2
	case 2:
		z = 3
}`
	// Find the colon of `case 2:`.
	colon := -1

	for i := range len(body) {
		if body[i] == ':' && i >= 6 && body[i-6:i] == "case 2" {
			colon = i

			break
		}
	}

	if colon < 0 {
		t.Fatal("failed to locate colon of case 2:")
	}

	if !isSwitchLabel(body, colon) {
		t.Fatal("expected isSwitchLabel to recognize 'case 2:' after preceding semicolon-less case with ternary")
	}
}
