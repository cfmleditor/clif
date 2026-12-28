package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/abspath"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// The words a knownIssues block takes, compared as settle gives them.
var (
	knownIssuesScopes     = []string{"open", "workspace", Inherit}
	knownIssuesSeverities = []string{"error", "warning", "information", "info", "hint", Inherit}
	knownIssuesKinds      = []string{GenerateUnresolved, GenerateLint, GenerateCFLint}
)

// valueProblems is what each setting's value gets wrong that its key's name
// and type cannot say: an entry that is dropped for what it leaves out, and a
// folder that is not there. dir is the config's directory; the folders are not
// looked for without one.
func valueProblems(data []byte, dir string) []string {
	var cfg JSON
	if json.Unmarshal(data, &cfg) != nil {
		return nil
	}

	out := frameworkProblems(cfg.Frameworks)
	out = append(out, knownIssuesProblems(cfg.KnownIssues)...)
	out = append(out, resolverProblems(&cfg)...)
	out = append(out, numberProblems(&cfg)...)
	out = append(out, cfg.Routes.Problems()...)

	if dir == "" {
		return out
	}

	return append(out, folderProblems(&cfg, dir)...)
}

func frameworkProblems(names []string) []string {
	unknown := UnknownFrameworks(names)
	if len(unknown) == 0 {
		return nil
	}

	return []string{fmt.Sprintf("\"frameworks\" names no preset called %s (known: %s)",
		strings.Join(unknown, ", "), strings.Join(KnownFrameworks(), ", "))}
}

func knownIssuesProblems(block *KnownIssuesConfig) []string {
	if block == nil {
		return nil
	}

	var out []string

	word := func(at, value string, allowed []string) {
		if v := settle(value, allowed[0]); !slices.Contains(allowed, v) {
			out = append(out, fmt.Sprintf("%q is %q, which is not one of %s", at, value, strings.Join(allowed, ", ")))
		}
	}

	word("knownIssues.scope", block.Scope, knownIssuesScopes)
	word("knownIssues.severity", block.Severity, knownIssuesSeverities)

	for i := range block.Files {
		at, f := fmt.Sprintf("knownIssues.files[%d]", i), &block.Files[i]

		if strings.TrimSpace(f.File) == "" {
			out = append(out, fmt.Sprintf("%q names no \"file\", so it does nothing", at))
		}

		word(at+".scope", f.Scope, knownIssuesScopes)
		word(at+".severity", f.Severity, knownIssuesSeverities)
		word(at+".generate", f.Generate, knownIssuesKinds)
	}

	return out
}

func noPrefixProblem(at string) string {
	return fmt.Sprintf("%q has no \"prefix\", so it does nothing: its \"match\" starts with no name to take one from", at)
}

func resolverProblems(cfg *JSON) []string {
	var out []string

	for i := range cfg.ComponentResolvers {
		r := &cfg.ComponentResolvers[i]
		at := fmt.Sprintf("componentResolvers[%d]", i)

		call := r.Call != nil && r.Call.Function != ""

		switch {
		case r.Match == "" && !call:
			out = append(out, fmt.Sprintf("%q has no \"match\", so it does nothing", at))
		case r.Resolve == "":
			out = append(out, fmt.Sprintf("%q has no \"resolve\", so it does nothing", at))
		case !call && parser.IsRegexMatch(r.Match):
			if err := parser.CheckRegexMatch(r.Match); err != nil {
				out = append(out, fmt.Sprintf("%q does nothing: its \"match\" is no regular expression: %v", at, err))
			} else if r.Prefix == "" {
				out = append(out, noPrefixProblem(at))
			}
		case r.Parser().Prefix == "":
			out = append(out, noPrefixProblem(at))
		default:
			captured := parser.PlaceholdersIn(r.Match)
			if call {
				captured = []int{1}
			}

			out = append(out, uncapturedProblem(at, r.Resolve, captured)...)
		}
	}

	for i, r := range cfg.PropertyResolvers {
		at := fmt.Sprintf("propertyResolvers[%d]", i)

		missing := ""

		for _, f := range [][2]string{{"match", r.Match}, {"resolve", r.Resolve}, {"attribute", r.Attribute}} {
			if f[1] == "" && missing == "" {
				missing = f[0]
			}
		}

		if missing != "" {
			out = append(out, fmt.Sprintf("%q has no %q, so it does nothing", at, missing))

			continue
		}

		out = append(out, uncapturedProblem(at, r.Resolve, parser.PlaceholdersIn(r.Match))...)
	}

	return out
}

// uncapturedProblem is what is said of a resolve that uses a placeholder its
// match does not capture, which is left in the component's path as written.
func uncapturedProblem(at, resolve string, captured []int) []string {
	for _, n := range parser.PlaceholdersIn(resolve) {
		if !slices.Contains(captured, n) {
			return []string{fmt.Sprintf("%q resolves to %q, but its \"match\" has no $%d", at, resolve, n)}
		}
	}

	return nil
}

func numberProblems(cfg *JSON) []string {
	var out []string

	atLeast := func(at string, value *int, least int) {
		if value != nil && *value < least {
			out = append(out, fmt.Sprintf("%q is %d, and is ignored: the least it takes is %d", at, *value, least))
		}
	}

	if f := cfg.Formatting; f != nil {
		atLeast("formatting.lineWidth", f.LineWidth, 1)
		atLeast("formatting.indentWidth", f.IndentWidth, 1)
		atLeast("formatting.paramBreakThreshold", f.ParamBreakThreshold, 0)
		atLeast("formatting.attrBreakThreshold", f.AttrBreakThreshold, 1)
	}

	return out
}

// folderProblems names each folder a setting gives that is not there, and each
// index pattern that starts with no workspace folder's name.
func folderProblems(cfg *JSON, dir string) []string {
	var (
		out   []string
		cache = cfpath.NewDirCache()
	)

	missing := func(at, folder string) {
		if folder == "" || exists(abspath.From(dir, filepath.FromSlash(folder))) {
			return
		}

		// Component paths are followed whatever their case.
		if !filepath.IsAbs(folder) && !strings.Contains(folder, "..") &&
			cfpath.FindFold(dir, strings.Trim(filepath.ToSlash(filepath.Clean(folder)), "/"), cache) != "" {
			return
		}

		out = append(out, fmt.Sprintf("%q is %q, and there is no such folder", at, folder))
	}

	for i, p := range cfg.WorkspacePaths {
		missing(fmt.Sprintf("workspacePaths[%d]", i), p)
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.Mappings)) {
		missing("mappings."+name, cfg.Mappings[name])
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.BeanPaths)) {
		missing("beanPaths."+name, cfg.BeanPaths[name])
	}

	for i, p := range cfg.CustomTagPaths {
		missing(fmt.Sprintf("customTagPaths[%d]", i), p.Directory)
	}

	folders := ResolvePathList(cfg.WorkspacePaths, dir)

	for i, g := range cfg.WorkspaceIndexGlobs {
		if len(resolveIndexGlobs([]string{g}, folders)) == 0 {
			out = append(out, fmt.Sprintf("\"workspaceIndexGlobs[%d]\" is %q, which does not start with the name of a folder in \"workspacePaths\", so it does nothing", i, g))
		}
	}

	return out
}
