package lint

import (
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/lint/report"
	cflog "github.com/cfmleditor/clif/internal/log"
)

// Lint runs on worker goroutines of its own, which no caller's recovery
// covers: a panic in one rule ended the language server, and every editor on
// it. Each is recovered where it is raised, and reported as a finding, since a
// file left out silently would read as one with nothing wrong in it.

// PluginErrorCode is CFLint's code for a rule that failed, which the finding
// for a recovered panic takes.
const PluginErrorCode = "PLUGIN_ERROR"

// recovering runs fn and reports whether it finished, recording a panic.
func recovering(what, file string, fn func()) (panicked any) {
	defer func() {
		if r := recover(); r != nil {
			cflog.Recovered(nil, what, r, cflog.String("file", file))

			panicked = r
		}
	}()

	fn()

	return nil
}

// pluginError is the finding for what, a rule or a file, that could not be
// linted. It is reported whatever the suppressions and minSeverity say: it is
// not about the code, and hiding it would pass a file that was not checked.
func pluginError(filePath, what string, panicked any) report.RunIssue {
	issue := report.Issue{
		ID:       PluginErrorCode,
		Severity: "ERROR",
		Message:  fmt.Sprintf("clif could not run %s on this file (an internal error, recorded on stderr or in the crash log): %v", what, panicked),
		Locations: []report.Location{{
			File: filePath, FileName: filepath.Base(filePath), Line: 1, Column: 1,
		}},
	}

	raw, err := json.Marshal(issue)
	if err != nil {
		issue.Message = strings.ToValidUTF8(issue.Message, "\uFFFD")
		issue.Locations[0].File = strings.ToValidUTF8(issue.Locations[0].File, "\uFFFD")
		issue.Locations[0].FileName = strings.ToValidUTF8(issue.Locations[0].FileName, "\uFFFD")

		if b, retryErr := json.Marshal(issue); retryErr == nil {
			raw = b
		}
	}

	return report.RunIssue{Issue: issue, Raw: raw}
}
