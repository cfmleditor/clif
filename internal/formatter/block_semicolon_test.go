package formatter

import "testing"

// TestSemicolonStaysOnTheBlockItEnds: `};` is common, and the `;` went to a
// line of its own.
func TestSemicolonStaysOnTheBlockItEnds(t *testing.T) {
	out := formatStable(t, `component {
	function a() {
		if (x) { y(); }; // each
		x = 1;;
		switch (x) { case 1: if (y) { z(); }; };
	};
	function b() {
		f(); // see }
		;
	}
};
`)

	for _, want := range []string{"}; // each", "x = 1;;", "            };\n        };", "f(); // see }\n", "\n};\n"} {
		assertContains(t, out, want)
	}

	const page = "<cfscript>\nif (x) { y(); };\n</cfscript>\n"
	assertContains(t, formatStable(t, page), "    };\n")
}

func TestSwitchKeepsBlankLines(t *testing.T) {
	out := formatStable(t, `component {
	function a() {
		switch (x) {
			case 1:
				b();

				c();
				d();
				break;

			case 2: case 3:
				e();
		}
	}
}
`)

	assertContains(t, out, "            b();\n\n            c();\n            d();\n            break;\n\n        case 2:\n        case 3:\n            e();\n        }\n")
}
