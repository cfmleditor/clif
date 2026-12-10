# Live VS Code parity checklist

The remaining step of [CFMLEDITOR-NATIVE-PARITY-2026-11-20.md](CFMLEDITOR-NATIVE-PARITY-2026-11-20.md):
the stdio replays (`make conformance`, `internal/server/conformance_providers_test.go`) pass, but
nobody has yet compared the two in an editor. Run each step twice, once with the CFMLEditor native
providers (LSP off) and once with clif running, and note any difference in what you see.

Setup: open `internal/server/testdata/conformance` as the workspace in VS Code with the CFMLEditor
extension. Run A with the LSP disabled; run B with `clif` enabled as the language server. Reload
the window between runs.

| # | File | Action | Expect (both runs) | A | B |
|---|------|--------|--------------------|---|---|
| 1 | `cfml/WidgetFactory.cfc` | F12 on `cfml.Widget` in `new cfml.Widget()` | Lands in `cfml/Widget.cfc` | | |
| 2 | `cfml/WidgetCallMethods.cfc` | F12 on `render` in `widget.render()` | Lands on `render` in `Widget.cfc`, name highlighted | | |
| 3 | `cfml/VariableDefinitions.cfm` | F12 on `urlVariable` | Lands on the assignment, name selected | | |
| 4 | `cfml/GlobalVariables.cfm` | F12 on `application.applicationVariable` | Lands in `Application.cfc` | | |
| 5 | any `.cfc` | Type `foo(` after a user function with named args | Signature popup, active parameter follows commas, ignores commas in quotes | | |
| 6 | `cfml/Widget.cfc` | Outline view / Ctrl+Shift+O | Component with Property/Constructor/Method children | | |
| 7 | any `.cfm` | Write `<style>a{color:#ff0000}</style>` | Colour swatch; picker edit writes `##ff0000` inside `<cfoutput>`, `#ff0000` outside | | |
| 8 | `cfml/Widget.cfc` | Hover `render` in `WidgetCallMethods.cfc` | Hover shows the function signature | | |
| 9 | `cfml/Widget.cfc` | Click `variables.name` | Every use highlighted | | |
| 10 | `cfml/Widget.cfc` | Fold all | Each `cffunction` and the multi-line comment fold | | |
| 11 | `cfml/WidgetFactory.cfc` | Go to Type Definition on a `cfml.Widget` typed argument | Lands in `Widget.cfc` (default settings) | | |

Record the result for each row here or in the parity doc, and open an issue for every row where A
and B differ.
