package lint

import "testing"

// A suppression above a #...# written over several lines covers all of it, and
// nothing after it.
func TestSuppressionCoversAMultiLineExpression(t *testing.T) {
	src := "<!--- @CFLintIgnore X --->\n#html.label(\n\ta = 1\n)\n\t.render( b )#\n#c#\n"
	s := ParseFileSuppressions("/x/a.cfm", src)

	for line, want := range map[int]bool{2: true, 3: true, 4: true, 5: true, 6: false} {
		if got := s.IsSuppressed(line, "X"); got != want {
			t.Errorf("line %d suppressed = %v, want %v", line, got, want)
		}
	}

	// A colour opens no expression.
	css := ParseFileSuppressions("/x/a.cfm", "<!--- @CFLintIgnore X --->\na { color: #fff;\n}\nb { color: #000; }\n")
	if css.IsSuppressed(3, "X") {
		t.Error("a colour's '#' was read as an expression's")
	}
}
