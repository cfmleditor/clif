package report

import (
	"strings"

	"go.lsp.dev/protocol"

	"github.com/cfmleditor/clif/internal/conv"
)

// NoSeverityFloor is the minRank that reports every issue, however trivial. It
// is deliberately larger than any rank in severityRank, so the comparison in
// MeetsFloor needs no special case for "no floor configured".
const NoSeverityFloor = 1 << 30

// severityRank orders CFLint's levels, most severe first. The order is
// com.cflint.Levels', which is the scale CFLint's own rule docs use, so
// `linting.minSeverity` is written in the vocabulary a user reads there rather
// than in LSP severities.
//
// The filter deliberately runs on this raw scale rather than on what
// mapSeverity returns. mapSeverity currently folds INFO and COSMETIC up onto
// Warning so they stay visible, which makes the mapped severities too coarse to
// filter on — a floor of WARNING applied after the fold would keep every INFO
// it was meant to drop.
var severityRank = map[string]int{
	"FATAL":    0,
	"CRITICAL": 1,
	"ERROR":    2,
	"WARNING":  3,
	"CAUTION":  4,
	"INFO":     5,
	"COSMETIC": 6,
}

// MinSeverityRank turns a configured `linting.minSeverity` into a rank for
// a lint engine, reporting whether the name was recognised. An empty string is
// not an error — it is the default, meaning no floor — but it is not
// recognised either, so a caller can tell "unset" from "set to something
// valid" and warn only about a genuine typo.
func MinSeverityRank(name string) (int, bool) {
	rank, ok := severityRank[strings.ToUpper(strings.TrimSpace(name))]

	return rank, ok
}

// MeetsFloor reports whether an issue at the given CFLint level is severe
// enough to report.
//
// A severity CFLint's enum does not list — UNKNOWN, or a level added upstream
// — is always reported, whatever the floor. The alternative is that an
// unrecognised level is silently dropped by a setting that never mentioned it,
// which is the same disappearing-diagnostic failure mapSeverity's default arm
// exists to avoid.
func MeetsFloor(severity string, minRank int) bool {
	rank, ok := MinSeverityRank(severity)
	if !ok {
		return true
	}

	return rank <= minRank
}

// mapSeverity folds CFLint's eight levels onto the LSP's four. The full set is
// com.cflint.Levels: FATAL, CRITICAL, ERROR, WARNING, CAUTION, INFO, COSMETIC,
// UNKNOWN.
//
// Nothing here may return Hint, and nothing may return Information: an editor
// shows neither by default. VS Code draws a Hint as a faint underline and keeps
// it out of the Problems panel entirely, and its Problems filter hides
// Information unless "Show Infos" is ticked -- so a CFLint issue mapped to
// either is reported by the server, counted in the "cflint scan complete" log
// line, and then invisible, which reads as a diagnostic that was never
// produced. Every level therefore lands on Error or Warning, including the
// default arm, so an unrecognised severity surfaces rather than disappearing.
//
// INFO and COSMETIC being Warnings is the interim part: they are advisory in
// CFLint's own scale, and the honest mapping is Information. Restoring that
// means changing the one arm below -- and is worth doing together with a
// config key, so the choice belongs to the workspace rather than to this
// switch.
func mapSeverity(s string) protocol.DiagnosticSeverity {
	switch strings.ToUpper(s) {
	case "ERROR", "FATAL", "CRITICAL":
		return protocol.DiagnosticSeverityError
	case "WARNING", "CAUTION":
		return protocol.DiagnosticSeverityWarning
	case "INFO", "COSMETIC":
		return protocol.DiagnosticSeverityWarning
	default:
		return protocol.DiagnosticSeverityWarning
	}
}

// EachDiagnostic calls fn with every issue location that meets the floor, and
// the file the issue names for it.
//
// A line or column below 1 is taken as the start: CFLint reports a negative
// column for some tag-file issues, which cast to a uint32 put the range past
// the end of the line.
func EachDiagnostic(issues []Issue, minRank int, fn func(file string, d protocol.Diagnostic)) {
	for _, issue := range issues {
		if !MeetsFloor(issue.Severity, minRank) {
			continue
		}

		sev := mapSeverity(issue.Severity)

		for i := range issue.Locations {
			loc := &issue.Locations[i]

			line := max(loc.Line-1, 0)
			col := max(loc.Column-1, 0)

			fn(loc.File, protocol.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: conv.Uint32(line), Character: conv.Uint32(col)},
					End:   protocol.Position{Line: conv.Uint32(line), Character: conv.Uint32(col)},
				},
				Severity: sev,
				Source:   protocol.NewOptional("lint"),
				Code:     protocol.String(issue.ID),
				Message:  protocol.String(loc.Message),
			})
		}
	}
}
