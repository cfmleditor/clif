package server

import (
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// A `// cflint ignore:` in the SQL of a script query is sent to the database.
func TestSuppressInAScriptQueryKeepsTheSQL(t *testing.T) {
	const (
		script = " // cflint ignore:SQL_SEMICOLON"
		above  = "// @CFLintIgnore SQL_SEMICOLON\n"
		tag    = "<!--- @CFLintIgnore SQL_SEMICOLON --->\n"
	)

	lines := []string{
		"component {",
		"\tfunction f() {",
		"\t\tquery name=\"q\" {```",
		"\t\t\tDELETE FROM a;",
		"\t\t\tDELETE FROM b;",
		"\t\t```}",
		"\t\tquery name=\"q\" {``` DELETE FROM a; ```}",
		"\t\tx = ```",
		"\t\t\t<cfset y = 1>",
		"\t\t```;",
		"\t}",
		"}",
	}

	for line, want := range map[int]string{
		2: "\t\t" + above + lines[2],
		3: "\t\t\t" + tag + lines[3],
		4: "\t\t\t" + tag + lines[4],
		5: lines[5] + script,
		6: lines[6] + script,
		7: "\t\t" + above + lines[7],
		8: "\t\t\t" + tag + lines[8],
		9: lines[9] + script,
	} {
		at := protocol.Position{Line: uint32(line), Character: 3}

		got, ok := quickFixed(t, "a.cfc", strings.Join(lines, "\n"), "Suppress", &protocol.Diagnostic{
			Range:  protocol.Range{Start: at, End: at},
			Source: protocol.NewOptional("lint"),
			Code:   protocol.String("SQL_SEMICOLON"),
		})

		fixed := append([]string(nil), lines...)
		fixed[line] = want

		if !ok || got != strings.Join(fixed, "\n") {
			t.Errorf("line %d: fixed = %q, want %q there", line, got, want)
		}
	}
}
