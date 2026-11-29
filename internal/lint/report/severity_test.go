package report

import (
	"testing"

	"go.lsp.dev/protocol"
)

func TestMapSeverity(t *testing.T) {
	cases := map[string]protocol.DiagnosticSeverity{
		"ERROR":    protocol.DiagnosticSeverityError,
		"error":    protocol.DiagnosticSeverityError, // case-insensitive
		"FATAL":    protocol.DiagnosticSeverityError,
		"CRITICAL": protocol.DiagnosticSeverityError,
		"critical": protocol.DiagnosticSeverityError,
		"WARNING":  protocol.DiagnosticSeverityWarning,
		"CAUTION":  protocol.DiagnosticSeverityWarning,
		"caution":  protocol.DiagnosticSeverityWarning,
		"INFO":     protocol.DiagnosticSeverityWarning,
		"COSMETIC": protocol.DiagnosticSeverityWarning,
		"UNKNOWN":  protocol.DiagnosticSeverityWarning,
		"":         protocol.DiagnosticSeverityWarning,
	}

	for input, want := range cases {
		if got := mapSeverity(input); got != want {
			t.Errorf("mapSeverity(%q) = %v, want %v", input, got, want)
		}
	}
}

// TestEveryCFLintLevelIsVisible states CFLint's severity enum in full and pins
// the rule that makes a CFLint issue reach the user at all: an editor shows
// neither Hint nor Information by default, so a level mapped to either is
// published, logged, and then invisible -- indistinguishable from a diagnostic
// that was never produced. The list is com.cflint.Levels, plus the empty string
// a missing severity arrives as.
func TestEveryCFLintLevelIsVisible(t *testing.T) {
	levels := []string{
		"FATAL", "CRITICAL", "ERROR", "WARNING", "CAUTION", "INFO", "COSMETIC", "UNKNOWN", "",
	}

	for _, level := range levels {
		got := mapSeverity(level)
		if got != protocol.DiagnosticSeverityError && got != protocol.DiagnosticSeverityWarning {
			t.Errorf("mapSeverity(%q) = %v; every level must map to Error or Warning, "+
				"since Hint and Information are hidden by default", level, got)
		}
	}
}

// TestMinSeverityRankOrdersCFLintsScale pins the order itself. The ranks are
// only meaningful relative to each other, so the test compares neighbours
// rather than asserting the numbers, which are free to change.
func TestMinSeverityRankOrdersCFLintsScale(t *testing.T) {
	ordered := []string{"FATAL", "CRITICAL", "ERROR", "WARNING", "CAUTION", "INFO", "COSMETIC"}

	for i := range len(ordered) - 1 {
		more, ok := MinSeverityRank(ordered[i])
		if !ok {
			t.Fatalf("MinSeverityRank(%q) not recognised", ordered[i])
		}

		less, ok := MinSeverityRank(ordered[i+1])
		if !ok {
			t.Fatalf("MinSeverityRank(%q) not recognised", ordered[i+1])
		}

		if more >= less {
			t.Errorf("%s should outrank %s, got %d and %d", ordered[i], ordered[i+1], more, less)
		}
	}

	if _, ok := MinSeverityRank(""); ok {
		t.Error("an empty minSeverity must report false, so a caller can tell unset from valid")
	}

	if _, ok := MinSeverityRank("nonsense"); ok {
		t.Error("an unrecognised minSeverity must report false")
	}

	if _, ok := MinSeverityRank("  warning  "); !ok {
		t.Error("minSeverity should tolerate case and surrounding space")
	}
}
