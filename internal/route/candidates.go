package route

import (
	"path/filepath"
	"strings"
)

// CandidateKind classifies a completion candidate produced from route rules.
type CandidateKind uint8

const (
	// CandidateController is a handler.action / controller.action route.
	CandidateController CandidateKind = iota
	// CandidateView is a view template route (e.g. "users/list").
	CandidateView
	// CandidateNamedRoute is a declarative named route from Router.cfc (.as("...")).
	CandidateNamedRoute
	// CandidateControllerName is a bare controller name (e.g. Wheels controller="users").
	CandidateControllerName
)

// Candidate is one concrete route string discovered from the workspace.
type Candidate struct {
	Value  string
	Kind   CandidateKind
	Detail string
	Path   string
	Method string
}

// ExpectedView describes the concrete view file a route rule expects on disk.
type ExpectedView struct {
	RelPath string // slash-separated path relative to workspace root, e.g. "views/users/list.cfm"
	BaseDir string // leading static directory segment(s) of the rule, e.g. "views"
	RuleIdx int
}

// ExpectedController describes the concrete controller component and action a
// route rule expects.
type ExpectedController struct {
	Component string // dot-path, e.g. "handlers.users"
	Method    string // action method name, e.g. "show"
	BaseDir   string // leading static package directory, e.g. "handlers"
	RuleIdx   int
}

// HasDynamicRules reports whether cfg relies on search-based or longest-dir
// heuristics where an unresolved route cannot safely be proved absent.
func HasDynamicRules(cfg *Config) bool {
	if cfg == nil {
		return false
	}

	for _, c := range cfg.Controllers {
		for _, m := range tmplRefs(c.Method) {
			if m[6] >= 0 && c.Method[m[6]:m[7]] == "search" {
				return true
			}
		}

		for _, m := range tmplRefs(c.Component) {
			if m[6] >= 0 && c.Component[m[6]:m[7]] == "search" {
				return true
			}
		}
	}

	for _, v := range cfg.Views {
		if v.LongestDir {
			return true
		}
	}

	return false
}

// MatchesAlias reports whether routeStr begins with any configured alias prefix.
func MatchesAlias(cfg *Config, routeStr string) bool {
	if cfg == nil || len(cfg.Aliases) == 0 {
		return false
	}

	segs := Split(routeStr)
	if len(segs) == 0 {
		return false
	}

	for _, exp := range cfg.expansions(segs) {
		if exp.alias != "" {
			return true
		}
	}

	return false
}

// ExpectedViews expands cfg.Views for routeStr into concrete relative file paths
// when rules use fixed positional templates (skipping LongestDir rules).
func ExpectedViews(cfg *Config, routeStr string) []ExpectedView {
	if cfg == nil {
		return nil
	}

	segs := Split(routeStr)
	if len(segs) == 0 {
		return nil
	}

	var out []ExpectedView

	for i, rule := range cfg.Views {
		if rule.LongestDir || rule.Path == "" {
			continue
		}

		rel, ok := expand(rule.Path, segs)
		if !ok || rel == "" {
			continue
		}

		exts := rule.Ext
		if len(exts) == 0 {
			exts = []string{".cfm"}
		}

		if rule.Root != "" {
			rel = strings.TrimSuffix(rule.Root, "/") + "/" + rel
		}

		full := rel
		if !strings.HasSuffix(strings.ToLower(full), strings.ToLower(exts[0])) {
			full += exts[0]
		}

		baseDir := staticLeadingDir(rule.Root, rule.Path)

		out = append(out, ExpectedView{
			RelPath: filepath.ToSlash(full),
			BaseDir: baseDir,
			RuleIdx: i,
		})
	}

	return out
}

// ExpectedControllers expands cfg.Controllers for routeStr into concrete
// (component, method) expectations for simple positional rules.
func ExpectedControllers(cfg *Config, routeStr string) []ExpectedController {
	if cfg == nil {
		return nil
	}

	segs := Split(routeStr)
	if len(segs) == 0 {
		return nil
	}

	var out []ExpectedController

	for i, rule := range cfg.Controllers {
		comp, ok := expand(rule.Component, segs)
		if !ok || comp == "" {
			continue
		}

		methods := expandAll(rule.Method, segs)
		if len(methods) != 1 || methods[0] == "" {
			continue
		}

		out = append(out, ExpectedController{
			Component: comp,
			Method:    methods[0],
			BaseDir:   staticLeadingDotDir(rule.Component),
			RuleIdx:   i,
		})
	}

	return out
}

// ViewBaseDirs returns the static root directories referenced by cfg.Views
// (e.g. "views", "subsystems") for workspace scanning during completion.
func ViewBaseDirs(cfg *Config) []string {
	if cfg == nil {
		return nil
	}

	seen := map[string]bool{}

	var out []string

	for _, rule := range cfg.Views {
		dir := staticLeadingDir(rule.Root, rule.Path)
		if dir == "" || seen[dir] {
			continue
		}

		seen[dir] = true
		out = append(out, dir)
	}

	return out
}

// ControllerRulePrefix extracts the static dot-prefix and captured segment
// count of a simple positional controller rule such as "handlers.${1}" ->
// ("handlers.", 1) or "handlers.${1}.${2}" -> ("handlers.", 2). ok is false for
// complex rules.
func ControllerRulePrefix(rule ControllerRule) (prefix string, segCount int, ok bool) {
	refs := tmplRefs(rule.Component)
	if len(refs) == 0 {
		return "", 0, false
	}

	prefix = rule.Component[:refs[0][0]]
	// Ensure trailing template segments are simple dotted placeholders (${1}, ${2}, ...).
	rest := rule.Component[refs[0][0]:]
	parts := strings.Split(rest, ".")

	for i, p := range parts {
		if !strings.HasPrefix(p, "${") || !strings.HasSuffix(p, "}") {
			return "", 0, false
		}

		if p != "${"+itoaSimple(i+1)+"}" {
			return "", 0, false
		}
	}

	// Method must be the next sequential segment (${segCount+1}).
	if rule.Method != "${"+itoaSimple(len(parts)+1)+"}" {
		return "", 0, false
	}

	return prefix, len(parts), true
}

// ViewRulePrefix extracts the static slash-prefix and extension of a simple
// positional view rule such as "views/${1}/${2}.cfm" -> ("views/", ".cfm", 2).
func ViewRulePrefix(rule ViewRule) (prefix, ext string, segCount int, ok bool) {
	if rule.LongestDir || rule.Path == "" {
		return "", "", 0, false
	}

	full := rule.Path
	if rule.Root != "" {
		full = strings.TrimSuffix(rule.Root, "/") + "/" + full
	}

	refs := tmplRefs(full)
	if len(refs) == 0 {
		return "", "", 0, false
	}

	prefix = full[:refs[0][0]]
	lastEnd := refs[len(refs)-1][1]
	suffix := full[lastEnd:]

	if suffix == "" {
		if len(rule.Ext) > 0 {
			ext = rule.Ext[0]
		} else {
			ext = ".cfm"
		}
	} else {
		ext = suffix
	}

	mid := full[refs[0][0]:lastEnd]
	parts := strings.Split(mid, "/")

	for i, p := range parts {
		if p != "${"+itoaSimple(i+1)+"}" {
			return "", "", 0, false
		}
	}

	return prefix, ext, len(parts), true
}

func staticLeadingDir(root, pathTmpl string) string {
	full := pathTmpl
	if root != "" {
		full = strings.TrimSuffix(root, "/") + "/" + full
	}

	if idx := strings.Index(full, "${"); idx >= 0 {
		full = full[:idx]
	}

	return strings.Trim(filepath.ToSlash(full), "/")
}

func staticLeadingDotDir(compTmpl string) string {
	s := compTmpl
	if idx := strings.Index(s, "${"); idx >= 0 {
		s = s[:idx]
	}

	s = strings.Trim(s, ".")
	if s == "" {
		return ""
	}

	return strings.ReplaceAll(s, ".", "/")
}

func itoaSimple(n int) string {
	if n >= 0 && n <= 9 {
		return string(rune('0' + n))
	}

	return ""
}
