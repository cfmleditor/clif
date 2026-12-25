package report

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/knownissues"
	"go.lsp.dev/protocol"
)

// RegenerateHint is the CFLint report header's how-to-regenerate line. It is
// the same whichever writes the report, so one regenerated from the editor and
// from the command line diffs clean.
const RegenerateHint = "clif lint --write <project>, or the editor's clif.exportLint command"

// engineHeader opens the report header line naming the lint engine that wrote
// it. clif check reads it back (EngineOf) so a baseline is compared with
// findings from the engine that produced it: native and CFLint word some
// findings differently, and entries match by exact message.
const engineHeader = "Lint engine: "

// legacyHeader is the first header line every CFLint known-issues report has
// carried. A report that has it but no engine line was written before the
// engine was recorded, when CFLint was the only engine.
const legacyHeader = "CFLint issues across the project"

// EngineOf reads the engine a known-issues report was written by from its
// header: the recorded name, "cflint" for a report from before engines were
// recorded, or "" when the file is not a generated lint report.
func EngineOf(content string) string {
	legacy := false

	for line := range strings.Lines(content) {
		h, ok := strings.CutPrefix(line, "# ")
		if !ok {
			if strings.TrimSpace(line) == "" {
				continue
			}

			break
		}

		h = strings.TrimSpace(h)

		if e, ok := strings.CutPrefix(h, engineHeader); ok {
			return strings.ToLower(strings.TrimSuffix(e, "."))
		}

		if strings.HasPrefix(h, legacyHeader) {
			legacy = true
		}
	}

	if legacy {
		return "cflint"
	}

	return ""
}

// Report is one generated CFLint known-issues file, before it is written.
type Report struct {
	Path    string
	Content string
	Entries int
}

// Reports splits a ScanFiles result across the target files: each gets the
// issues under its own directory, the deepest when directories nest, as a
// known-issues file relative to that directory, its header naming the engine
// that found them. It also returns how many issues fell under no target.
func Reports(found map[string][]protocol.Diagnostic, targets []string, version, engine string) ([]Report, int) {
	return reports(found, targets, version, engine, func(file string) string { return knownissues.DeepestTarget(file, targets) })
}

// WholeReport is Reports for one report that leaves nothing out, a file outside
// target's directory being named from there ("../two/a.cfc"): what is printed
// has nowhere else to say what it did not hold.
func WholeReport(found map[string][]protocol.Diagnostic, target, version, engine string) ([]Report, int) {
	return reports(found, []string{target}, version, engine, func(string) string { return target })
}

func reports(found map[string][]protocol.Diagnostic, targets []string, version, engine string, targetOf func(file string) string) ([]Report, int) {
	rows := map[string][]knownissues.Row{}
	left := 0

	for file, diags := range found {
		t := targetOf(file)

		rel, err := filepath.Rel(filepath.Dir(t), file)
		if t == "" || err != nil {
			left += len(diags)

			continue
		}

		for i := range diags {
			d := &diags[i]

			rows[t] = append(rows[t], knownissues.Row{
				Path:     filepath.ToSlash(rel),
				Line:     int(d.Range.Start.Line) + 1,
				Col:      int(d.Range.Start.Character) + 1,
				Severity: knownissues.SeverityName(d.Severity),
				Code:     diagnosticCode(d),
				Message:  diagnosticMessage(d),
			})
		}
	}

	out := make([]Report, 0, len(targets))

	for _, t := range targets {
		var b strings.Builder

		knownissues.Write(&b, []string{
			"CFLint issues across the project, one per line: path:line:col: [severity RULE] message.",
			"Paths are relative to this file's directory. Listed under knownIssues in .clif.json",
			`with "generate": "lint", the entries show as lint diagnostics, and a file's give way`,
			"to CFLint's own results once it is linted on save. Regenerate with:",
			"  " + RegenerateHint,
			fmt.Sprintf("%d entries; clif %s.", len(rows[t]), version),
			engineHeader + engine + ".",
		}, rows[t])

		out = append(out, Report{Path: t, Content: b.String(), Entries: len(rows[t])})
	}

	return out, left
}

func diagnosticCode(d *protocol.Diagnostic) string {
	switch c := d.Code.(type) {
	case protocol.String:
		return string(c)
	case nil:
		return ""
	default:
		return fmt.Sprint(c)
	}
}

func diagnosticMessage(d *protocol.Diagnostic) string {
	if m, ok := d.Message.(protocol.String); ok {
		return string(m)
	}

	return ""
}
