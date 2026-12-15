package lint

import (
	"fmt"
	"strings"

	"github.com/cfmleditor/clif/internal/lint/report"
)

func init() {
	registerCompatRules(DefaultRegistry)
}

func registerCompatRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "DATEFORMAT_UPPERCASE_D",
		DefaultSeverity: "WARNING",
		Check:           checkDateFormatUppercaseD,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "IMPLICIT_CRYPTO_ALGORITHM",
		DefaultSeverity: "WARNING",
		Check:           checkImplicitCryptoAlgorithm,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "DEPRECATED_CFML_FEATURE",
		DefaultSeverity: "WARNING",
		Check:           checkDeprecatedCFMLFeature,
		OptIn:           true,
	})
}

// ---------------------------------------------------------------------------
// 9. DATEFORMAT_UPPERCASE_D
// ---------------------------------------------------------------------------

var namedDateMasks = map[string]bool{
	"short": true, "medium": true, "long": true, "full": true,
	"iso": true, "iso8601": true,
}

func checkDateFormatUppercaseD(fc *FileContext) []report.Issue {
	var out []report.Issue

	forEachCodeCall(fc, true, func(name string, offset int, argsText string, isMember bool) {
		lower := strings.ToLower(name)
		switch lower {
		case "dateformat", "datetimeformat", "lsdateformat", "lsdatetimeformat":
		default:
			return
		}

		args := splitArgs(argsText)

		maskPos := 1
		if isMember {
			maskPos = 0
		}

		maskArg, ok := namedOrPositionalArg(args, "mask", maskPos)
		if !ok {
			return
		}

		mask, ok := unquoteSimpleLiteral(maskArg)
		if !ok || mask == "" || namedDateMasks[strings.ToLower(strings.TrimSpace(mask))] {
			return
		}

		if maskHasUppercaseD(mask) {
			msg := fmt.Sprintf("Date format mask %q in %s() contains uppercase 'D' (day-of-year 1-366 in modern CFML); use lowercase 'd'/'dd' for day-of-month.", mask, name)
			out = append(out, fc.IssueAt(offset, msg, mask))
		}
	})

	return out
}

// maskHasUppercaseD reports whether mask contains an unescaped uppercase 'D'
// outside single-quoted literal segments (e.g. `'Date:' yyyy-mm-dd`).
func maskHasUppercaseD(mask string) bool {
	inQuote := false

	for i := range len(mask) {
		c := mask[i]
		if c == '\'' {
			inQuote = !inQuote

			continue
		}

		if !inQuote && c == 'D' {
			return true
		}
	}

	return false
}

// ---------------------------------------------------------------------------
// 10. IMPLICIT_CRYPTO_ALGORITHM
// ---------------------------------------------------------------------------

func checkImplicitCryptoAlgorithm(fc *FileContext) []report.Issue {
	var out []report.Issue

	forEachCodeCall(fc, false, func(name string, offset int, argsText string, _ bool) {
		lower := strings.ToLower(name)

		var (
			algPos int
			minReq int
		)

		switch lower {
		case "hash":
			algPos = 1
			minReq = 1
		case "encrypt", "decrypt", "encryptbinary", "decryptbinary":
			algPos = 2
			minReq = 2
		default:
			return
		}

		args := splitArgs(argsText)
		if len(args) < minReq {
			return
		}

		if _, hasAlg := namedOrPositionalArg(args, "algorithm", algPos); !hasAlg {
			msg := name + "() called without an explicit algorithm argument; default algorithms changed across CFML engine versions (e.g. MD5 -> SHA-256, CFMX_COMPAT -> AES)."
			out = append(out, fc.IssueAt(offset, msg, name))
		}
	})

	return out
}

// ---------------------------------------------------------------------------
// 11. DEPRECATED_CFML_FEATURE
// ---------------------------------------------------------------------------

var deprecatedCFMLTags = map[string]string{
	"cfajaxproxy":   "<cfajaxproxy> is deprecated/removed in modern CFML engines; use standard REST endpoints and fetch().",
	"cfgrid":        "<cfgrid> is deprecated/removed in modern CFML engines; use an HTML/JS data grid.",
	"cfpod":         "<cfpod> is deprecated/removed in modern CFML engines.",
	"cfwindow":      "<cfwindow> is deprecated/removed in modern CFML engines; use a standard HTML dialog/modal.",
	"cflayout":      "<cflayout> is deprecated/removed in modern CFML engines; use CSS layout.",
	"cflayoutarea":  "<cflayoutarea> is deprecated/removed in modern CFML engines; use CSS layout.",
	"cftooltip":     "<cftooltip> is deprecated/removed in modern CFML engines.",
	"cftree":        "<cftree> is deprecated/removed in modern CFML engines.",
	"cfmediaplayer": "<cfmediaplayer> is deprecated/removed in modern CFML engines; use HTML5 <audio>/<video>.",
	"cfmap":         "<cfmap> is deprecated/removed in modern CFML engines.",
	"cfslider":      "<cfslider> is deprecated/removed in modern CFML engines; use <input type=\"range\">.",
	"cfcalendar":    "<cfcalendar> is deprecated/removed in modern CFML engines; use <input type=\"date\">.",
	"cfapplet":      "<cfapplet> is deprecated/removed (Java applets are unsupported).",
}

var deprecatedCFMLFuncs = map[string]string{
	"parameterexists": "parameterExists() is deprecated/removed in modern CFML; use structKeyExists().",
	"isdefined":       "isDefined() triggers implicit scope lookups and is discouraged in modern CFML; prefer structKeyExists().",
	"gettemplatepath": "getTemplatePath() is deprecated; use getBaseTemplatePath() or getCurrentTemplatePath().",
}

func checkDeprecatedCFMLFeature(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, tag := range fc.Tags() {
		if tag.Close {
			continue
		}

		if msg, ok := deprecatedCFMLTags[tag.Name]; ok {
			out = append(out, fc.IssueAt(tag.Start, msg, tag.Name))
		}
	}

	forEachCodeCall(fc, false, func(name string, offset int, _ string, _ bool) {
		if msg, ok := deprecatedCFMLFuncs[strings.ToLower(name)]; ok {
			out = append(out, fc.IssueAt(offset, msg, name))
		}
	})

	return out
}
