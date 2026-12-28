package server

import (
	"testing"

	"go.lsp.dev/protocol"
)

// The comment would make the file not empty, and so suppress nothing.
func TestAnEmptyFileOffersNoSuppression(t *testing.T) {
	for code, want := range map[string]bool{"AVOID_EMPTY_FILES": false, "GLOBAL_VAR": true} {
		d := protocol.Diagnostic{Source: protocol.NewOptional("lint")}
		if got := isSuppressibleLintDiag(&d, code); got != want {
			t.Errorf("%s: suppressible = %v, want %v", code, got, want)
		}
	}
}
