package lint

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/lint/report"
)

// ConfigProblems is what a .clif.json's linting block names that lint does not
// know: a severity floor, which is then no floor, and a rule. A misspelled rule
// in includes leaves out the one meant, so a list of only those lints nothing
// and passes. The rules are the native engine's; CFLint knows others, so with
// another engine only the severities are checked.
func ConfigProblems(engine, minSeverity string, o ConfigOverrides) []string {
	var problems []string

	if minSeverity != "" && !isSeverity(minSeverity) {
		problems = append(problems, fmt.Sprintf("linting.minSeverity is %q, which is not a lint level, so every level is reported", minSeverity))
	}

	name, _ := config.NormalizeLintEngine(engine)
	native := name == config.LintEngineNative

	for _, code := range o.Includes {
		if native && strings.TrimSpace(code) != "" && !DefaultRegistry.Has(code) {
			problems = append(problems, fmt.Sprintf("linting.includes names %s, which is not a rule", code))
		}
	}

	for _, code := range slices.Sorted(maps.Keys(o.Rules)) {
		if native && !DefaultRegistry.Has(code) {
			problems = append(problems, fmt.Sprintf("linting.rules names %s, which is not a rule", code))
		}

		switch value := strings.ToLower(strings.TrimSpace(o.Rules[code])); value {
		case "", "off", "false", "disabled", "none", "on", "true", "enabled":
		default:
			if !isSeverity(value) {
				problems = append(problems, fmt.Sprintf("linting.rules sets %s to %q, which is not on, off or a lint level", code, o.Rules[code]))
			}
		}
	}

	return problems
}

func isSeverity(name string) bool {
	_, ok := report.MinSeverityRank(name)

	return ok
}
