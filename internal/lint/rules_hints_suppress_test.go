package lint

import "testing"

// Suppressing any rule above a component or a function took the comment for its
// hint, and between a hint and what it describes hid the hint.
func TestASuppressionIsNotAHint(t *testing.T) {
	for before, want := range map[string]bool{
		"/** @CFLintIgnore MISSING_VAR */\n":                                  false,
		"/**\n * @CFLintIgnore MISSING_VAR\n */\n":                            false,
		"<!--- @CFLintIgnore MISSING_VAR --->\n":                              false,
		"// @CFLintIgnore MISSING_VAR\n":                                      false,
		"// Says hello.\n":                                                    false,
		"/**/\n":                                                              false,
		"/** Says hello. */\n":                                                true,
		"/**\n * Says hello.\n * @CFLintIgnore MISSING_VAR\n */\n":            true,
		"/** Says hello. */\n// @CFLintIgnore MISSING_VAR\n":                  true,
		"/** Says hello. */\n\t/* @CFLintIgnore MISSING_VAR */\n\t":           true,
		"<!--- Says hello. --->\r\n<!--- @CFLintIgnore MISSING_VAR --->\r\n":  true,
		"/** Says hello. */\nx = 1; // @CFLintIgnore MISSING_VAR\n":           false,
		"/** Says hello. */\n// @CFLintIgnore A_RULE\n// @CFLintIgnore B\n\t": true,
		"@CFLintIgnore */":                                                    false,
		"@CFLintIgnore --->":                                                  false,
	} {
		if got := hasPrecedingDocComment(before+"component {}", len(before)); got != want {
			t.Errorf("%q: a hint %v, want %v", before, got, want)
		}
	}
}

func TestHasDocArgTagReadsTheWholeName(t *testing.T) {
	for doc, want := range map[string]bool{
		"@id The row.": true, "* @ID.hint The row.": true, "@id": false, "@index The row.": false, "": false,
		"@index One.\n * @id Two.": true,
	} {
		if got := hasDocArgTag(doc, "id"); got != want {
			t.Errorf("%q: %v, want %v", doc, got, want)
		}
	}
}
