package lint

import (
	"fmt"

	"github.com/cfmleditor/clif/internal/lint/report"
)

func init() {
	DefaultRegistry.Register(Rule{
		Code:            "UNUSED_SUPPRESSION",
		DefaultSeverity: "WARNING",
		OptIn:           true,
		PostPass:        true,
		Check:           checkUnusedSuppressions,
	})

	DefaultRegistry.Register(Rule{
		Code:            "MISPLACED_SUPPRESSION",
		DefaultSeverity: "WARNING",
		OptIn:           true,
		PostPass:        true,
		Check:           checkMisplacedSuppressions,
	})
}

// checkUnusedSuppressions flags `@CFLintIgnore`, `// cflint ignore:`, and
// `<!--- CFLINT-DISABLE --->` directives that did not suppress any finding
// produced by an enabled rule in the current lint run.
func checkUnusedSuppressions(fc *FileContext) []report.Issue {
	if fc.noSuppress || fc.suppressions == nil || len(fc.ranRules) == 0 {
		return nil
	}

	var issues []report.Issue

	for _, d := range fc.suppressions.Directives() {
		if d.Matched > 0 {
			continue
		}

		if d.Code != "LINE" && !fc.ranRules[d.Code] {
			continue
		}

		msg := fmt.Sprintf("Unused suppression for %s: no matching finding in its scope.", d.Code)
		if d.Code == "LINE" {
			msg = "Unused CFLINT-DISABLE directive: no findings suppressed in its scope."
		}

		issues = append(issues, report.Issue{
			Message: msg,
			Locations: []report.Location{{
				Line:     d.Line,
				Column:   1,
				Variable: d.Code,
				Message:  msg,
			}},
		})
	}

	return issues
}

// checkMisplacedSuppressions flags suppression comments placed where they
// silence too much:
//   - CFQUERYPARAM_REQ / QUERYPARAM_REQ placed directly above `<cfquery>`,
//     which silences the entire query instead of the specific SQL line;
//   - any suppression placed directly above `<cfoutput>` that hides more than
//     one finding.
func checkMisplacedSuppressions(fc *FileContext) []report.Issue {
	if fc.suppressions == nil {
		return nil
	}

	var issues []report.Issue

	for _, d := range fc.suppressions.Directives() {
		switch d.TargetTag {
		case "cfquery":
			if d.Code == "CFQUERYPARAM_REQ" || d.Code == "QUERYPARAM_REQ" {
				msg := fmt.Sprintf("Suppression for %s is placed above <cfquery>, silencing the entire query; place it directly above the SQL line holding the interpolation instead.", d.Code)
				issues = append(issues, report.Issue{
					Message: msg,
					Locations: []report.Location{{
						Line:     d.Line,
						Column:   1,
						Variable: d.Code,
						Message:  msg,
					}},
				})
			}
		case "cfoutput":
			if !fc.noSuppress && d.Matched > 1 {
				msg := fmt.Sprintf("Suppression for %s on <cfoutput> hides %d findings; narrow it to the specific line(s) instead.", d.Code, d.Matched)
				issues = append(issues, report.Issue{
					Message: msg,
					Locations: []report.Location{{
						Line:     d.Line,
						Column:   1,
						Variable: d.Code,
						Message:  msg,
					}},
				})
			}
		}
	}

	return issues
}
