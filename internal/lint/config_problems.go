package lint

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/vfs"
)

// ConfigProblems is what a .clif.json's linting block names that lint does not
// know: a severity floor, which is then no floor, and a rule. A misspelled rule
// in includes leaves out the one meant, so a list of only those lints nothing
// and passes.
func ConfigProblems(minSeverity string, o ConfigOverrides) []string {
	var problems []string

	if minSeverity != "" && !isSeverity(minSeverity) {
		problems = append(problems, fmt.Sprintf("linting.minSeverity is %q, which is not a lint level, so every level is reported", minSeverity))
	}

	for _, code := range o.Includes {
		if strings.TrimSpace(code) != "" && !DefaultRegistry.Has(code) {
			problems = append(problems, fmt.Sprintf("linting.includes names %s, which is not a rule", code))
		}
	}

	for _, p := range unknownParams(o.Parameters) {
		problems = append(problems, "linting.parameters "+p)
	}

	for _, code := range slices.Sorted(maps.Keys(o.Rules)) {
		if !DefaultRegistry.Has(code) {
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

// RCProblems is what the .cflintrc files that apply to files get wrong in their
// lists of rules, each with the file's path: a list under a name lint does not
// read, an entry with no code, and an include that is no rule. Lint is left
// with fewer rules by it, down to none, and passed.
func RCProblems(files []string) []string {
	var problems []string

	// CheckConfigs has read them all by now, and reported what it could not.
	_ = eachConfigDir(files, func(dir string) (bool, error) {
		path := filepath.Join(dir, ConfigFile)

		rc, found, err := readRCFile(path)
		if err != nil || !found {
			return false, err
		}

		for _, p := range rcListProblems(path, &rc) {
			problems = append(problems, path+": "+p)
		}

		return rc.InheritParent != nil && !*rc.InheritParent, nil
	})

	return problems
}

func rcListProblems(path string, rc *rcFile) []string {
	var (
		problems, unknown []string
		noCode            int
	)

	if data, err := vfs.ReadRegular(path); err == nil {
		var object map[string]json.RawMessage

		_ = json.Unmarshal(data, &object)

		for _, key := range []string{"include", "exclude"} {
			if object[key] != nil {
				problems = append(problems, fmt.Sprintf("%q is not read: the list is %q", key, key+"s"))
			}
		}
	}

	for _, e := range slices.Concat(rc.Includes, rc.Excludes) {
		if strings.TrimSpace(e.Code) == "" {
			noCode++
		}
	}

	if noCode > 0 {
		problems = append(problems, fmt.Sprintf("%d of the rules it lists have no \"code\"", noCode))
	}

	for _, e := range rc.Includes {
		if strings.TrimSpace(e.Code) != "" && !DefaultRegistry.Has(e.Code) {
			unknown = append(unknown, e.Code)
		}
	}

	if len(unknown) > 0 {
		problems = append(problems, "includes names what is not a rule: "+strings.Join(unknown, ", "))
	}

	for _, p := range unknownParams(rc.Parameters) {
		problems = append(problems, "parameters "+p)
	}

	return problems
}

func isSeverity(name string) bool {
	_, ok := report.MinSeverityRank(name)

	return ok
}
