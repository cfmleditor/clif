package report

import (
	"encoding/json"
	"io"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/abspath"
	"github.com/cfmleditor/clif/internal/confine"
)

// sonarEngineID is the engine SonarQube files these issues under.
const sonarEngineID = "clif"

// sonarQuality is the software quality each rule's findings affect in
// SonarQube; a rule not listed affects maintainability.
var sonarQuality = map[string]string{
	// Injection and exposure.
	"CFQUERYPARAM_REQ":            "SECURITY",
	"QUERYPARAM_REQ":              "SECURITY",
	"AVOID_USING_EVALUATE":        "SECURITY",
	"AVOID_USING_CFEXECUTE_TAG":   "SECURITY",
	"FUNCTION_ACCESS_REMOTE":      "SECURITY",
	"ADDTOKEN_ATTR":               "SECURITY",
	"AVOID_USING_DEBUG_ATTR":      "SECURITY",
	"AVOID_USING_CFSETTING_DEBUG": "SECURITY",
	"AVOID_USING_ISDEBUGMODE":     "SECURITY",
	"AVOID_USING_CFDUMP_TAG":      "SECURITY",
	"AVOID_USING_WRITEDUMP":       "SECURITY",
	"XSS_UNESCAPED_OUTPUT":        "SECURITY",
	"XSS_WRONG_ENCODING_CONTEXT":  "SECURITY",
	"LEGACY_XSS_ENCODER":          "SECURITY",
	"OPEN_REDIRECT_CFLOCATION":    "SECURITY",
	"COMMAND_INJECTION_CFEXECUTE": "SECURITY",
	"PATH_TRAVERSAL_FILE_OP":      "SECURITY",
	"WEAK_CRYPTO_HASH":            "SECURITY",
	"SSRF_CFHTTP":                 "SECURITY",
	"SSRF_CFHTTP_ARG":             "SECURITY",
	"INSECURE_APP_SETTINGS":       "SECURITY",
	"INSECURE_COOKIE":             "SECURITY",
	"HARDCODED_PERMISSION":        "SECURITY",
	"SECRET_IN_FORM_VALUE":        "SECURITY",
	"WINDOW_OPEN_NO_NOOPENER":     "SECURITY",
	"CSRF_MISSING_TOKEN":          "SECURITY",
	"CSRF_MISSING_FORM_TOKEN":     "SECURITY",

	// Code that misbehaves at run time.
	"PARSE_ERROR":               "RELIABILITY",
	"MISSING_VAR":               "RELIABILITY",
	"GLOBAL_VAR":                "RELIABILITY",
	"ARG_VAR_CONFLICT":          "RELIABILITY",
	"COMPARE_INSTEAD_OF_ASSIGN": "RELIABILITY",
	"INVALID_EXTENDS_TARGET":    "RELIABILITY",
	"INVALID_IMPLEMENTS_TARGET": "RELIABILITY",
	"MISSING_INTERFACE_METHOD":  "RELIABILITY",
	"IMPLICIT_STRUCT_CREATION":  "RELIABILITY",
	"UNSCOPED_REQUEST_VARIABLE": "RELIABILITY",
	"INVALID_SOURCE_CHARACTER":  "RELIABILITY",
	"CLOSURE_IN_TAG_CODE":       "RELIABILITY",
	"UNRESOLVED":                "RELIABILITY",
	"AVOID_USING_ABORT":         "RELIABILITY",
	"AVOID_USING_CFABORT_TAG":   "RELIABILITY",
}

// sonarImpactSeverity maps a CFLint level onto SonarQube's impact severity.
func sonarImpactSeverity(severity string) string {
	switch strings.ToUpper(severity) {
	case "FATAL", "CRITICAL", "ERROR":
		return "HIGH"
	case "WARNING":
		return "MEDIUM"
	default:
		return "LOW"
	}
}

var sonarSeverityRank = map[string]int{"LOW": 0, "MEDIUM": 1, "HIGH": 2}

// sonarAttribute is the clean-code attribute SonarQube shows for a rule.
func sonarAttribute(code, quality string) string {
	switch {
	case quality == "SECURITY":
		return "TRUSTWORTHY"
	case quality == "RELIABILITY":
		return "LOGICAL"
	case strings.HasPrefix(code, "VAR_"), strings.HasPrefix(code, "METHOD_"), strings.HasPrefix(code, "ARGUMENT_"),
		strings.HasPrefix(code, "COMPONENT_"), strings.HasPrefix(code, "FILE_SHOULD"):
		return "IDENTIFIABLE"
	default:
		return "CONVENTIONAL"
	}
}

// WriteSonar writes the run in SonarQube's generic external issue format (the
// one with a rules array, SonarQube 10.3 and later), for
// sonar.externalIssuesReportPaths. Unlike SARIF it says what each rule
// affects: a SQL injection finding arrives as a security issue and a naming
// one as maintainability. A rule's impact severity is the highest level its
// findings carry in this run. Paths under root are written relative to it,
// which must be the scanner's project base directory.
func WriteSonar(w io.Writer, run *Run, root string) error {
	type impact struct {
		SoftwareQuality string `json:"softwareQuality"`
		Severity        string `json:"severity"`
	}

	type rule struct {
		ID                 string   `json:"id"`
		Name               string   `json:"name"`
		Description        string   `json:"description"`
		EngineID           string   `json:"engineId"`
		CleanCodeAttribute string   `json:"cleanCodeAttribute"`
		Impacts            []impact `json:"impacts"`
	}

	type textRange struct {
		StartLine int `json:"startLine"`
	}

	type location struct {
		Message   string     `json:"message"`
		FilePath  string     `json:"filePath"`
		TextRange *textRange `json:"textRange,omitempty"`
	}

	type issue struct {
		RuleID          string   `json:"ruleId"`
		PrimaryLocation location `json:"primaryLocation"`
	}

	var (
		rules  []rule
		byCode = map[string]int{}
		issues = make([]issue, 0, len(run.Issues))
	)

	for i := range run.Issues {
		is := &run.Issues[i]
		code := strings.ToUpper(is.ID)
		quality := sonarQuality[code]

		if quality == "" {
			quality = "MAINTAINABILITY"
		}

		sev := sonarImpactSeverity(is.Severity)

		if idx, ok := byCode[code]; ok {
			if sonarSeverityRank[sev] > sonarSeverityRank[rules[idx].Impacts[0].Severity] {
				rules[idx].Impacts[0].Severity = sev
			}
		} else {
			byCode[code] = len(rules)
			rules = append(rules, rule{
				ID:                 code,
				Name:               code,
				Description:        "clif lint rule " + code + ".",
				EngineID:           sonarEngineID,
				CleanCodeAttribute: sonarAttribute(code, quality),
				Impacts:            []impact{{SoftwareQuality: quality, Severity: sev}},
			})
		}

		for j := range is.Locations {
			loc := &is.Locations[j]

			path := loc.File
			if rel, err := filepath.Rel(root, loc.File); err == nil && root != "" && abspath.Rooted(loc.File) && confine.Within(loc.File, []string{root}) {
				// Slashed on every platform, as SARIF's are: a report made on
				// Windows is read by a scanner that may not run there.
				path = filepath.ToSlash(rel)
			}

			msg := loc.Message
			if msg == "" {
				msg = is.Message
			}

			l := location{Message: strings.Join(strings.Fields(msg), " "), FilePath: filepath.ToSlash(path)}
			if loc.Line > 0 {
				l.TextRange = &textRange{StartLine: loc.Line}
			}

			issues = append(issues, issue{RuleID: code, PrimaryLocation: l})
		}
	}

	if rules == nil {
		rules = []rule{}
	}

	out, err := json.MarshalIndent(struct {
		Rules  []rule  `json:"rules"`
		Issues []issue `json:"issues"`
	}{rules, issues}, "", "  ")
	if err != nil {
		return err
	}

	_, err = w.Write(append(out, '\n'))

	return err
}
