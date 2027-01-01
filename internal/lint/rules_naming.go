package lint

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerNamingRules(DefaultRegistry)
}

func registerNamingRules(reg *Registry) {
	// Component naming rules.
	reg.Register(Rule{Code: "COMPONENT_INVALID_NAME", DefaultSeverity: "INFO", Check: checkComponentInvalidName})
	reg.Register(Rule{Code: "COMPONENT_ALLCAPS_NAME", DefaultSeverity: "INFO", Check: checkComponentAllCapsName})
	reg.Register(Rule{Code: "COMPONENT_TOO_SHORT", DefaultSeverity: "INFO", Check: checkComponentTooShort})
	reg.Register(Rule{Code: "COMPONENT_TOO_LONG", DefaultSeverity: "INFO", Check: checkComponentTooLong})
	reg.Register(Rule{Code: "COMPONENT_TOO_WORDY", DefaultSeverity: "INFO", Check: checkComponentTooWordy})
	reg.Register(Rule{Code: "COMPONENT_IS_TEMPORARY", DefaultSeverity: "INFO", Check: checkComponentIsTemporary})
	reg.Register(Rule{Code: "COMPONENT_HAS_PREFIX_OR_POSTFIX", DefaultSeverity: "INFO", Check: checkComponentHasPrefixOrPostfix})

	// Method naming rules.
	reg.Register(Rule{Code: "METHOD_ALLCAPS_NAME", DefaultSeverity: "INFO", Check: checkMethodAllCapsName})
	reg.Register(Rule{Code: "METHOD_INVALID_NAME", DefaultSeverity: "INFO", Check: checkMethodInvalidName})
	reg.Register(Rule{Code: "METHOD_TOO_SHORT", DefaultSeverity: "INFO", Check: checkMethodTooShort})
	reg.Register(Rule{Code: "METHOD_TOO_LONG", DefaultSeverity: "INFO", Check: checkMethodTooLong})
	reg.Register(Rule{Code: "METHOD_TOO_WORDY", DefaultSeverity: "INFO", Check: checkMethodTooWordy})
	reg.Register(Rule{Code: "METHOD_IS_TEMPORARY", DefaultSeverity: "INFO", Check: checkMethodIsTemporary})
	reg.Register(Rule{Code: "METHOD_HAS_PREFIX_OR_POSTFIX", DefaultSeverity: "INFO", Check: checkMethodHasPrefixOrPostfix})

	// Argument naming rules.
	reg.Register(Rule{Code: "ARGUMENT_ALLCAPS_NAME", DefaultSeverity: "INFO", Check: checkArgAllCapsName})
	reg.Register(Rule{Code: "ARGUMENT_INVALID_NAME", DefaultSeverity: "INFO", Check: checkArgInvalidName})
	reg.Register(Rule{Code: "ARGUMENT_TOO_SHORT", DefaultSeverity: "INFO", Check: checkArgTooShort})
	reg.Register(Rule{Code: "ARGUMENT_TOO_LONG", DefaultSeverity: "INFO", Check: checkArgTooLong})
	reg.Register(Rule{Code: "ARGUMENT_TOO_WORDY", DefaultSeverity: "INFO", Check: checkArgTooWordy})
	reg.Register(Rule{Code: "ARGUMENT_HAS_PREFIX_OR_POSTFIX", DefaultSeverity: "INFO", Check: checkArgHasPrefixOrPostfix})
	reg.Register(Rule{Code: "ARGUMENT_IS_TEMPORARY", DefaultSeverity: "INFO", Check: checkArgIsTemporary})

	// Scope & variable naming rules.
	reg.Register(Rule{Code: "SCOPE_ALLCAPS_NAME", DefaultSeverity: "INFO", Check: checkScopeAllCapsName})
	reg.Register(Rule{Code: "VAR_INVALID_NAME", DefaultSeverity: "INFO", Check: checkVarInvalidName})
	reg.Register(Rule{Code: "VAR_ALLCAPS_NAME", DefaultSeverity: "INFO", Check: checkVarAllCapsName})
	reg.Register(Rule{Code: "VAR_TOO_SHORT", DefaultSeverity: "INFO", Check: checkVarTooShort})
	reg.Register(Rule{Code: "VAR_TOO_LONG", DefaultSeverity: "INFO", Check: checkVarTooLong})
	reg.Register(Rule{Code: "VAR_TOO_WORDY", DefaultSeverity: "INFO", Check: checkVarTooWordy})
	reg.Register(Rule{Code: "VAR_IS_TEMPORARY", DefaultSeverity: "INFO", Check: checkVarIsTemporary})
	reg.Register(Rule{Code: "VAR_HAS_PREFIX_OR_POSTFIX", DefaultSeverity: "INFO", Check: checkVarHasPrefixOrPostfix})
}

// --- Pure-Go naming classifiers (no regex) ---

func isAllCapsName(s string) bool {
	hasLetter := false

	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			return false
		}

		if c >= 'A' && c <= 'Z' {
			hasLetter = true
		}
	}

	return hasLetter
}

func isValidPascalCase(s string) bool {
	if s == "" || s[0] < 'A' || s[0] > 'Z' {
		return false
	}

	for i := 1; i < len(s); i++ {
		c := s[i]

		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum {
			return false
		}
	}

	return true
}

func isValidCamelVarName(s string) bool {
	if s == "" {
		return false
	}

	// Standard CFML variable names start with a lowercase letter (all-caps is
	// checked separately by VAR_ALLCAPS_NAME).
	if s[0] >= 'A' && s[0] <= 'Z' {
		return isAllCapsName(s)
	}

	return (s[0] >= 'a' && s[0] <= 'z') || s[0] == '_'
}

// nameCase is how the names a checker reads are to be written: its case
// parameter, camelCase or PascalCase, or fallback. An all-caps name is left to
// the ALLCAPS rules, and one with an underscore is separated by those.
func nameCase(fc *FileContext, checker, fallback string) (valid func(name string) bool, wanted string) {
	wanted = fallback

	switch strings.ToLower(fc.RC.firstParam(checker + ".case")) {
	case "camelcase":
		wanted = "camelCase"
	case "pascalcase":
		wanted = "PascalCase"
	}

	if wanted == "camelCase" {
		return isValidCamelVarName, wanted
	}

	return func(name string) bool {
		return isValidPascalCase(name) || isAllCapsName(name) ||
			(fallback != wanted && strings.Contains(name, "_"))
	}, wanted
}

func countCamelWords(s string) int {
	if s == "" {
		return 0
	}

	words := 1

	for i := 1; i < len(s); i++ {
		prev := s[i-1]
		cur := s[i]

		if cur == '_' {
			if i+1 < len(s) && s[i+1] != '_' {
				words++
			}

			continue
		}

		if prev >= 'a' && prev <= 'z' && cur >= 'A' && cur <= 'Z' {
			words++
		}
	}

	return words
}

var temporaryWords = []string{
	"temp", "tmp", "var", "func", "obj", "object", "bool", "struct",
	"string", "array", "comp", "my",
}

func isTemporaryName(s string) bool {
	low := strings.ToLower(s)
	for _, w := range temporaryWords {
		if low == w {
			return true
		}

		// Prefix match followed by uppercase or `_` (e.g. `tempStruct`).
		if len(s) > len(w) && strings.HasPrefix(low, w) {
			next := s[len(w)]
			if (next >= 'A' && next <= 'Z') || next == '_' {
				return true
			}
		}

		// Postfix match starting with uppercase or `_` (e.g. `dateObj`).
		if len(s) > len(w) && strings.HasSuffix(low, w) {
			pos := len(s) - len(w)
			if (s[pos] >= 'A' && s[pos] <= 'Z') || (pos > 0 && s[pos-1] == '_') {
				return true
			}
		}
	}

	return false
}

// hungarianPrefixes and hungarianPostfixes are the ones CFLint avoids, as
// CFLint itself answered for a file declaring every candidate
// (TestPrefixAndPostfixRulesFlagWhatCFLintFlags): a longer list here flagged
// names CFLint accepts (expirationDate, iCount) and missed `this` and `my`.
var hungarianPrefixes = []string{
	"s", "st", "str", "o", "obj", "b", "q", "a", "arr", "this", "my",
}

var hungarianPostfixes = []string{
	"s", "q", "o", "str", "obj", "arr",
}

// nameAffixes are the prefixes and suffixes a checker's names are not to have,
// and the names it lets have one.
type nameAffixes struct {
	prefixes, suffixes, ignored []string
}

// nameAffixesOf reads them for checker, whose parameters name kind, "Argument"
// or "Variable" (FlagArgumentNamePrefix).
func nameAffixesOf(fc *FileContext, checker, kind string) nameAffixes {
	a := nameAffixes{prefixes: hungarianPrefixes, suffixes: hungarianPostfixes}

	if list, ok := fc.RC.firstListParam(checker + ".Flag" + kind + "NamePrefix"); ok {
		a.prefixes = list
	}

	if list, ok := fc.RC.firstListParam(checker + ".Flag" + kind + "NameSuffix"); ok {
		a.suffixes = list
	}

	a.ignored, _ = fc.RC.firstListParam(checker + ".ignorePrefixPostfixOn")

	return a
}

func hasPrefixOrPostfix(s string) bool {
	return (&nameAffixes{prefixes: hungarianPrefixes, suffixes: hungarianPostfixes}).in(s)
}

// in reports whether s has one of the prefixes or suffixes.
func (a *nameAffixes) in(s string) bool {
	low := strings.ToLower(s)
	if low == "thistag" || low == "thattag" || listHolds(a.ignored, s) {
		return false
	}

	for _, p := range a.prefixes {
		if len(s) > len(p) && lex.HasPrefixFold(s, p) {
			next := s[len(p)]
			if (next >= 'A' && next <= 'Z') || next == '_' {
				return true
			}
		}
	}

	for _, p := range a.suffixes {
		if len(s) > len(p) && strings.EqualFold(s[len(s)-len(p):], p) {
			pos := len(s) - len(p)
			if s[pos] >= 'A' && s[pos] <= 'Z' && pos > 0 && s[pos-1] >= 'a' && s[pos-1] <= 'z' {
				return true
			}

			if pos > 0 && s[pos-1] == '_' {
				return true
			}
		}
	}

	return false
}

// --- Component naming ---

func componentNameAndOffset(fc *FileContext) (string, int, bool) {
	if !strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return "", 0, false
	}

	compName := strings.TrimSuffix(filepath.Base(fc.Path), filepath.Ext(fc.Path))

	for _, tag := range fc.Tags("cfcomponent") {
		if !tag.Close {
			return compName, tag.Start, true
		}
	}

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		sc := parser.NewSourceScanner(r.Text)
		for {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF {
				break
			}

			if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "component") {
				return compName, r.Offset + tok.Offset, true
			}
		}
	}

	return compName, 0, true
}

func checkComponentInvalidName(fc *FileContext) []report.Issue {
	name, off, ok := componentNameAndOffset(fc)
	valid, wanted := nameCase(fc, "ComponentNameChecker", "PascalCase")

	if !ok || valid(name) {
		return nil
	}

	return []report.Issue{fc.IssueAt(off, fmt.Sprintf("Component name %s is not a valid name. Please use %s.", name, wanted), "")}
}

func checkComponentAllCapsName(fc *FileContext) []report.Issue {
	name, off, ok := componentNameAndOffset(fc)
	if !ok || !isAllCapsName(name) {
		return nil
	}

	return []report.Issue{fc.IssueAt(off, fmt.Sprintf("Component name %s should not be all caps.", name), "")}
}

func checkComponentTooShort(fc *FileContext) []report.Issue {
	name, off, ok := componentNameAndOffset(fc)
	minLen := rcIntParam(fc, 3, "ComponentNameChecker.minLength")

	if !ok || len(name) >= minLen {
		return nil
	}

	return []report.Issue{fc.IssueAt(off, fmt.Sprintf("Component name %s is shorter than %d characters.", name, minLen), "")}
}

func checkComponentTooLong(fc *FileContext) []report.Issue {
	name, off, ok := componentNameAndOffset(fc)
	maxLen := rcIntParam(fc, 20, "ComponentNameChecker.maxLength")

	if !ok || len(name) <= maxLen {
		return nil
	}

	return []report.Issue{fc.IssueAt(off, fmt.Sprintf("Component name %s is longer than %d characters.", name, maxLen), "")}
}

func checkComponentTooWordy(fc *FileContext) []report.Issue {
	name, off, ok := componentNameAndOffset(fc)
	maxWords := rcIntParam(fc, 3, "ComponentNameChecker.maxWords")

	if !ok || countCamelWords(name) <= maxWords {
		return nil
	}

	return []report.Issue{fc.IssueAt(off, fmt.Sprintf("Component name %s is too wordy (more than %d words).", name, maxWords), "")}
}

func checkComponentIsTemporary(fc *FileContext) []report.Issue {
	name, off, ok := componentNameAndOffset(fc)
	if !ok || !isTemporaryName(name) {
		return nil
	}

	return []report.Issue{fc.IssueAt(off, fmt.Sprintf("Component name %s could be named better.", name), "")}
}

func checkComponentHasPrefixOrPostfix(fc *FileContext) []report.Issue {
	name, off, ok := componentNameAndOffset(fc)
	if !ok || !hasPrefixOrPostfix(name) {
		return nil
	}

	return []report.Issue{fc.IssueAt(off, fmt.Sprintf("Component name %s has prefix or postfix and could be named better.", name), "")}
}

// --- Method naming ---

func checkMethodAllCapsName(fc *FileContext) []report.Issue {
	var out []report.Issue

	spans := fc.ParseResult().FunctionSpans()
	for i := range spans {
		sp := &spans[i]
		if sp.Name != "" && isAllCapsName(sp.Name) {
			out = append(out, issueInFunc(fc, sp.Start, fmt.Sprintf("Method name %s should not be all caps.", sp.Name), "", sp.Name))
		}
	}

	return out
}

func checkMethodTooLong(fc *FileContext) []report.Issue {
	maxLen := rcIntParam(fc, 25, "MethodNameChecker.maxLength")

	return checkMethodNames(fc, func(name string) (bool, string) {
		if len(name) > maxLen {
			return true, fmt.Sprintf("Method name %s is longer than %d characters.", name, maxLen)
		}

		return false, ""
	})
}

func checkMethodInvalidName(fc *FileContext) []report.Issue {
	valid, wanted := nameCase(fc, "MethodNameChecker", "camelCase")

	return checkMethodNames(fc, func(name string) (bool, string) {
		if !valid(name) {
			return true, fmt.Sprintf("Method name %s is not a valid name. Please use %s or underscores.", name, wanted)
		}

		return false, ""
	})
}

func checkMethodTooShort(fc *FileContext) []report.Issue {
	minLen := rcIntParam(fc, 3, "MethodNameChecker.minLength")

	return checkMethodNames(fc, func(name string) (bool, string) {
		if len(name) < minLen {
			return true, fmt.Sprintf("Method name %s is shorter than %d characters.", name, minLen)
		}

		return false, ""
	})
}

func checkMethodTooWordy(fc *FileContext) []report.Issue {
	maxWords := rcIntParam(fc, 5, "MethodNameChecker.maxWords")

	return checkMethodNames(fc, func(name string) (bool, string) {
		if countCamelWords(name) > maxWords {
			return true, fmt.Sprintf("Method name %s is too wordy (more than %d words).", name, maxWords)
		}

		return false, ""
	})
}

func checkMethodIsTemporary(fc *FileContext) []report.Issue {
	return checkMethodNames(fc, func(name string) (bool, string) {
		if isTemporaryName(name) {
			return true, fmt.Sprintf("Method name %s could be named better.", name)
		}

		return false, ""
	})
}

func checkMethodHasPrefixOrPostfix(fc *FileContext) []report.Issue {
	return checkMethodNames(fc, func(name string) (bool, string) {
		if hasPrefixOrPostfix(name) {
			return true, fmt.Sprintf("Method name %s has prefix or postfix and could be named better.", name)
		}

		return false, ""
	})
}

func checkMethodNames(fc *FileContext, pred func(name string) (bool, string)) []report.Issue {
	var out []report.Issue

	spans := fc.ParseResult().FunctionSpans()
	for i := range spans {
		sp := &spans[i]
		if sp.Name == "" {
			continue
		}

		if ok, msg := pred(sp.Name); ok {
			out = append(out, issueInFunc(fc, sp.Start, msg, sp.Name, sp.Name))
		}
	}

	return out
}

// --- Argument naming ---

type namedArg struct {
	name     string
	offset   int
	funcName string
}

func collectAllFunctionArgs(fc *FileContext) []namedArg {
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []namedArg

	for i := range spans {
		sp := &spans[i]
		if sp.Params >= 0 {
			if pText := sp.ParamsText(src); pText != "" {
				a := &unusedFuncAnalysis{localSeen: newScopedNames(nil), used: newScopedNames(nil), paramNames: map[string]bool{}}
				collectUnusedScriptParams(pText, sp.Params, a)

				for _, p := range a.params {
					out = append(out, namedArg{name: p.name, offset: p.offset, funcName: sp.Name})
				}
			}
		} else {
			body := sp.BodyText(src)
			for _, tag := range parser.CFTags(body, "cfargument") {
				if tag.Close {
					continue
				}

				if name, ok := tag.Attr("name"); ok && strings.TrimSpace(name) != "" {
					out = append(out, namedArg{name: strings.TrimSpace(name), offset: sp.Body + tag.Start, funcName: sp.Name})
				}
			}
		}
	}

	return out
}

func checkArgNames(fc *FileContext, pred func(name string) (bool, string)) []report.Issue {
	var out []report.Issue

	for _, a := range fc.functionArgs() {
		if ok, msg := pred(a.name); ok {
			out = append(out, issueInFunc(fc, a.offset, msg, a.name, a.funcName))
		}
	}

	return out
}

func checkArgAllCapsName(fc *FileContext) []report.Issue {
	return checkArgNames(fc, func(name string) (bool, string) {
		if isAllCapsName(name) {
			return true, fmt.Sprintf("Argument %s should not be all caps.", name)
		}

		return false, ""
	})
}

func checkArgInvalidName(fc *FileContext) []report.Issue {
	valid, wanted := nameCase(fc, "ArgumentNameChecker", "camelCase")

	return checkArgNames(fc, func(name string) (bool, string) {
		if !valid(name) {
			return true, fmt.Sprintf("Argument %s is not a valid name. Please use %s or underscores.", name, wanted)
		}

		return false, ""
	})
}

func checkArgTooShort(fc *FileContext) []report.Issue {
	minLen := rcIntParam(fc, 3, "ArgumentNameChecker.minLength")

	return checkArgNames(fc, func(name string) (bool, string) {
		if len(name) < minLen {
			return true, fmt.Sprintf("Argument %s is shorter than %d characters.", name, minLen)
		}

		return false, ""
	})
}

func checkArgTooLong(fc *FileContext) []report.Issue {
	maxLen := rcIntParam(fc, 20, "ArgumentNameChecker.maxLength")

	return checkArgNames(fc, func(name string) (bool, string) {
		if len(name) > maxLen {
			return true, fmt.Sprintf("Argument %s is longer than %d characters.", name, maxLen)
		}

		return false, ""
	})
}

func checkArgTooWordy(fc *FileContext) []report.Issue {
	maxWords := rcIntParam(fc, 4, "ArgumentNameChecker.maxWords")

	return checkArgNames(fc, func(name string) (bool, string) {
		if countCamelWords(name) > maxWords {
			return true, fmt.Sprintf("Argument %s is too wordy (more than %d words).", name, maxWords)
		}

		return false, ""
	})
}

func checkArgHasPrefixOrPostfix(fc *FileContext) []report.Issue {
	affixes := nameAffixesOf(fc, "ArgumentNameChecker", "Argument")

	return checkArgNames(fc, func(name string) (bool, string) {
		if affixes.in(name) {
			return true, fmt.Sprintf("Argument has prefix or postfix %s and could be named better.", name)
		}

		return false, ""
	})
}

func checkArgIsTemporary(fc *FileContext) []report.Issue {
	return checkArgNames(fc, func(name string) (bool, string) {
		if isTemporaryName(name) {
			return true, fmt.Sprintf("Argument %s could be named better.", name)
		}

		return false, ""
	})
}

// --- Scope & variable naming ---

var defaultIgnoreUpperCaseScopes = map[string]bool{
	"cgi": true, "url": true, "request": true, "form": true,
	"cookie": true, "session": true, "application": true, "server": true, "client": true,
}

func checkScopeAllCapsName(fc *FileContext) []report.Issue {
	var out []report.Issue

	reported := map[string]bool{}

	ignored, set := fc.RC.firstListParam("VariableNameChecker.ignoreUpperCaseScopes")
	ignores := func(scope string) bool {
		if set {
			return listHolds(ignored, scope)
		}

		return defaultIgnoreUpperCaseScopes[scope]
	}

	scan := func(text string, baseOffset int) {
		sc := parser.NewSourceScanner(text)

		var prev parser.Token

		cur := sc.NextSkipComments()
		for cur.Kind != parser.TokEOF {
			next := sc.NextSkipComments()

			if cur.Kind == parser.TokIdent && prev.Kind != parser.TokDot && readsAsScope(cur, next) {
				low := strings.ToLower(cur.Value)
				if cfmlScopes[low] && !ignores(low) && isAllCapsName(cur.Value) && !reported[low] {
					reported[low] = true

					out = append(out, fc.IssueAt(baseOffset+cur.Offset, fmt.Sprintf("Scope %s should not be all caps.", cur.Value), cur.Value))
				}
			}

			prev = cur
			cur = next
		}
	}

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			scan(r.Text, r.Offset)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close {
			continue
		}

		txt := tag.Text()
		if len(txt) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		scan(txt[innerStart:len(txt)-1], tag.Start+innerStart)
	}

	return out
}

// readsAsScope reports whether tok, followed by next, stands for the scope of
// that name: THIS.x, or THIS and ARGUMENTS alone (`return THIS`), which no
// variable is called. Any other scope's name alone may be one's.
func readsAsScope(tok, next parser.Token) bool {
	switch next.Kind {
	case parser.TokDot:
		return true
	case parser.TokEquals, parser.TokColon, parser.TokLParen:
		return false
	default:
		return strings.EqualFold(tok.Value, "this") || strings.EqualFold(tok.Value, "arguments")
	}
}

type varNameSite struct {
	name          string
	offset        int
	ignoreAllCaps bool
	// scope is the one it is written with, lower case: ignoreAllCapsInScopes
	// says whether its names may be all caps.
	scope string
}

// boundNames is the attributes naming the variables each tag writes, for the
// tags whose names are read with the others: <cfquery name> is read apart, as
// it may hold an expression.
var boundNames = func() map[string][]string {
	names := make(map[string][]string, len(scriptTagOutputAttrs)+1)
	for tag, attrs := range scriptTagOutputAttrs {
		names[tag] = slices.Sorted(maps.Keys(attrs))
	}

	names["cfquery"] = []string{"result"}
	names["cfparam"] = []string{"name"}

	return names
}()

// collectVarNameSites gathers variable declaration, assignment, and query-name
// sites checked by VariableNameChecker.
func collectVarNameSites(fc *FileContext) []varNameSite {
	var sites []varNameSite

	// 1. `<cfquery name="...">`
	for _, tag := range fc.Tags("cfquery") {
		if tag.Close {
			continue
		}

		raw, ok := tag.Attr("name")
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}

		trimmed := strings.TrimSpace(raw)
		if strings.Contains(trimmed, "#") {
			// Check identifiers inside `#...#` in dynamic query names (e.g. `q_count_total_#q_get_sites.site_id#`).
			for _, id := range extractHashRootIdents(trimmed) {
				sites = append(sites, varNameSite{name: id, offset: tag.Start})
			}

			continue
		}

		if prefix, after, found := strings.Cut(trimmed, "."); found {
			sites = append(sites, varNameSite{name: after, offset: tag.Start, scope: strings.ToLower(prefix)})
		} else {
			sites = append(sites, varNameSite{name: trimmed, offset: tag.Start})
		}
	}

	// 2. Script regions & `<cfset>` / `<cfif>` / `<cfreturn>` expressions.
	scan := func(text string, baseOffset int) {
		sites = append(sites, scanScriptVarNameSites(&fc.tokens, text, baseOffset, fc.functionBodies(), true)...)
	}

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			sites = append(sites, scanScriptVarNameSites(&fc.tokens, r.Text, r.Offset, fc.functionBodies(), false)...)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close {
			continue
		}

		txt := tag.Text()
		if len(txt) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		scan(txt[innerStart:len(txt)-1], tag.Start+innerStart)
	}

	// The #...# expressions CFML evaluates in tag regions: every CF tag's
	// attributes (<cfloop array="#items#">) and a <cfoutput>'s body.
	src := fc.Text()
	outputOpen := -1

	for _, tag := range parser.CFTags(src) {
		if !tag.Close {
			txt := tag.Text()
			forEachHashExpr(txt, func(expr string, off int) { scan(expr, tag.Start+off) })
		}

		if strings.EqualFold(tag.Name, "cfoutput") {
			switch {
			case !tag.Close && !strings.HasSuffix(strings.TrimSpace(tag.Text()), "/>"):
				outputOpen = tag.Start + len(tag.Text())
			case tag.Close && outputOpen >= 0 && outputOpen <= tag.Start:
				forEachHashExpr(src[outputOpen:tag.Start], func(expr string, off int) { scan(expr, outputOpen+off) })

				outputOpen = -1
			}
		}

		// The variables a tag writes: <cfloop index="i">, item="oThing",
		// <cfsavecontent variable="local.x">, <cfparam name="url.x">.
		if !tag.Close {
			for _, attr := range boundNames[strings.ToLower(tag.Name)] {
				v, ok := tag.Attr(attr)
				if !ok || strings.ContainsAny(v, "#") || strings.TrimSpace(v) == "" {
					continue
				}

				v = strings.TrimSpace(v)
				if !strings.Contains(v, ".") {
					sites = append(sites, varNameSite{name: v, offset: tag.Start})
				} else if scope, name, _ := strings.Cut(v, "."); cfmlScopes[strings.ToLower(scope)] {
					// arguments.data.mode writes mode.
					name = name[strings.LastIndexByte(name, '.')+1:]
					sites = append(sites, varNameSite{name: name, offset: tag.Start, ignoreAllCaps: true})
				}
			}
		}
	}

	return sites
}

func extractHashRootIdents(s string) []string {
	var out []string

	forEachHashExpr(s, func(expr string, _ int) {
		tok := parser.NewSourceScanner(expr).NextSkipComments()
		if tok.Kind == parser.TokIdent && !cfmlScopes[strings.ToLower(tok.Value)] {
			out = append(out, tok.Value)
		}
	})

	return out
}

// scanScriptVarNameSites reads text, script or, with expression set, a tag's or
// a #...#'s, where a `{` at the start opens a struct literal.
func scanScriptVarNameSites(tokens *tokenCache, text string, baseOffset int, bodies *spanIndex, expression bool) []varNameSite {
	toks := tokens.of(text)

	sc2 := varNameScan{toks: toks, baseOffset: baseOffset, bodies: bodies}

	for i := 0; i < len(toks); i++ {
		switch toks[i].Kind {
		case parser.TokLBrace:
			isStruct := i == 0 && expression || i > 0 && isStructLiteralPredecessor(toks[i-1])
			sc2.braceStack = append(sc2.braceStack, isStruct)
			sc2.callStack = append(sc2.callStack, false)
		case parser.TokLParen:
			sc2.callStack = append(sc2.callStack, i > 0 && opensCallArguments(toks[i-1]))
		case parser.TokLBracket:
			sc2.callStack = append(sc2.callStack, false)
		case parser.TokRParen, parser.TokRBracket:
			sc2.closeBracket()
		case parser.TokRBrace:
			sc2.closeBracket()

			if len(sc2.braceStack) > 0 {
				sc2.braceStack = sc2.braceStack[:len(sc2.braceStack)-1]
			}
		case parser.TokIdent:
			i = sc2.ident(i)
		default:
		}
	}

	return sc2.sites
}

// opensCallArguments reports whether a parenthesis after prev opens a call's
// arguments, or a function's parameters, rather than a condition or a grouping.
func opensCallArguments(prev parser.Token) bool {
	switch prev.Kind {
	case parser.TokRParen, parser.TokRBracket:
		return true
	case parser.TokIdent:
		switch low := strings.ToLower(prev.Value); low {
		case "function", "lock", "transaction", "savecontent", "param":
			return true
		default:
			return !cfmlKeywords[low] || cfmlTypeNames[low]
		}
	default:
		return false
	}
}

// varNameScan is scanScriptVarNameSites' state: the tokens, the open braces
// (true for a struct literal's), every open bracket (true for a call's
// arguments) and the sites found so far.
type varNameScan struct {
	toks       []parser.Token
	baseOffset int
	bodies     *spanIndex
	braceStack []bool
	callStack  []bool
	sites      []varNameSite
}

func (s *varNameScan) add(tok parser.Token, ignoreAllCaps bool) {
	s.sites = append(s.sites, varNameSite{name: tok.Value, offset: s.baseOffset + tok.Offset, ignoreAllCaps: ignoreAllCaps})
}

func (s *varNameScan) closeBracket() {
	if n := len(s.callStack); n > 0 {
		s.callStack = s.callStack[:n-1]
	}
}

// inArguments reports whether the scan is directly inside a call's arguments,
// where `name = value` names the called function's argument, not a variable.
func (s *varNameScan) inArguments() bool {
	return len(s.callStack) > 0 && s.callStack[len(s.callStack)-1]
}

// callsAt reports whether the token after i opens a call's arguments.
func (s *varNameScan) callsAt(i int) bool {
	return i+1 < len(s.toks) && s.toks[i+1].Kind == parser.TokLParen
}

// dottedAt reports whether tokens i+1 and i+2 are `.name`.
func (s *varNameScan) dottedAt(i int) bool {
	return i+2 < len(s.toks) && s.toks[i+1].Kind == parser.TokDot && s.toks[i+2].Kind == parser.TokIdent
}

// ident records the sites the identifier at i makes, and returns the index of
// the last token it consumed.
func (s *varNameScan) ident(i int) int {
	toks := s.toks
	tok := toks[i]
	low := strings.ToLower(tok.Value)

	prevKind := parser.TokEOF
	if i > 0 {
		prevKind = toks[i-1].Kind
	}

	if inStaticPath(toks, i) {
		return i
	}

	if prevKind == parser.TokDot {
		// A member, at any depth, read or written (prc.oCurrentAuthor,
		// getFoo().oAfterCall): CFLint checks every reference by name, not
		// only a declaration. A method call (`.hasPermission(`) is no variable.
		if !s.callsAt(i) && !cfmlKeywords[low] {
			s.add(tok, true)
		}

		return i
	}

	switch {
	// 1. `var name`
	case low == "var" && i+1 < len(toks) && toks[i+1].Kind == parser.TokIdent:
		s.add(toks[i+1], false)

		return i + 1

	// `for( name in ... )`, which writes name as `name = ...` does.
	case i >= 2 && prevKind == parser.TokLParen && strings.EqualFold(toks[i-2].Value, "for") &&
		i+1 < len(toks) && strings.EqualFold(toks[i+1].Value, "in"):
		s.add(tok, !s.bodies.inBody(s.baseOffset+tok.Offset))

	// 2. `local.name` / `variables.name` / `this.name`
	case cfmlScopes[low] && s.dottedAt(i):
		s.add(toks[i+2], false)
		s.sites[len(s.sites)-1].scope = low

		return i + 2

	// A `new` or `import` path names a component, not variables:
	// `new models.User()` reads neither models nor User.
	case low == "new" || low == "import":
		j := i + 1
		for j < len(toks) && (toks[j].Kind == parser.TokIdent || toks[j].Kind == parser.TokDot) {
			j++
		}

		return j - 1

	// The root of a dotted name (qq in qq.rrr, an argument's too), but not a
	// scope, which case 2 took, nor ColdBox's rc and prc, which CFLint leaves
	// alone.
	case s.dottedAt(i) && !cfmlKeywords[low] && low != "rc" && low != "prc":
		s.add(tok, true)

	// 3. Struct literal key `key = val` (inside `{ ... }`)
	case len(s.braceStack) > 0 && s.braceStack[len(s.braceStack)-1] &&
		i+1 < len(toks) && (toks[i+1].Kind == parser.TokEquals || toks[i+1].Kind == parser.TokColon) &&
		(i == 0 || prevKind == parser.TokLBrace || prevKind == parser.TokComma):
		if !cfmlKeywords[low] {
			s.add(tok, false)
		}

	// 4. Bare assignment `name = ...` (outside functions -> ignoreAllCaps, e.g. `VARIABLE = 10` in component body)
	case isDirectAssignLHS(toks, i) && !cfmlKeywords[low] && !cfmlScopes[low]:
		if s.inArguments() {
			break
		}

		s.add(tok, !s.bodies.inBody(s.baseOffset+tok.Offset))

	// 5. Bare read of an identifier with a `$` in its name inside a function
	// (TestBox's `$assert.isEqual( ... )`): CFLint checks it where it is read,
	// and no name with a `$` passes the rules, so the read is the only place a
	// variable a base class declares is seen.
	case strings.Contains(tok.Value, "$") && !s.callsAt(i) && s.bodies.inBody(s.baseOffset+tok.Offset):
		s.add(tok, false)

	// 6. Bare read of an uppercase-starting identifier inside a function (e.g. `LocalData` in sample1_228.cfc)
	case !cfmlKeywords[low] && !cfmlScopes[low] &&
		tok.Value[0] >= 'A' && tok.Value[0] <= 'Z' && !isAllCapsName(tok.Value) &&
		!s.callsAt(i) && s.bodies.inBody(s.baseOffset+tok.Offset):
		s.add(tok, false)
	}

	return i
}

func checkVarNames(fc *FileContext, pred func(site varNameSite) (bool, string)) []report.Issue {
	var out []report.Issue

	seen := map[string]bool{}

	allCapsScopes, set := fc.RC.firstListParam("VariableNameChecker.ignoreAllCapsInScopes")
	if !set {
		allCapsScopes = []string{"this", "variables"}
	}

	excluded, _ := fc.RC.firstListParam("VariableNameChecker.ExclusionList")

	for _, site := range fc.varNameSites() {
		if (site.ignoreAllCaps || listHolds(allCapsScopes, site.scope)) && isAllCapsName(site.name) || listHolds(excluded, site.name) {
			continue
		}

		low := strings.ToLower(site.name)
		if seen[low] {
			continue
		}

		if ok, msg := pred(site); ok {
			seen[low] = true

			out = append(out, fc.IssueAt(site.offset, msg, site.name))
		}
	}

	return out
}

func checkVarInvalidName(fc *FileContext) []report.Issue {
	valid, wanted := nameCase(fc, "VariableNameChecker", "camelCase")

	return checkVarNames(fc, func(site varNameSite) (bool, string) {
		if !valid(site.name) {
			return true, fmt.Sprintf("Variable %s is not a valid name. Please use %s or underscores.", site.name, wanted)
		}

		return false, ""
	})
}

func checkVarAllCapsName(fc *FileContext) []report.Issue {
	return checkVarNames(fc, func(site varNameSite) (bool, string) {
		if isAllCapsName(site.name) {
			return true, fmt.Sprintf("Variable %s should not be all caps.", site.name)
		}

		return false, ""
	})
}

func checkVarTooShort(fc *FileContext) []report.Issue {
	minLen := rcIntParam(fc, 3, "VariableNameChecker.minLength")

	return checkVarNames(fc, func(site varNameSite) (bool, string) {
		if len(site.name) < minLen {
			return true, fmt.Sprintf("Variable %s is shorter than %d characters.", site.name, minLen)
		}

		return false, ""
	})
}

func checkVarTooLong(fc *FileContext) []report.Issue {
	maxLen := rcIntParam(fc, 20, "VariableNameChecker.maxLength")

	return checkVarNames(fc, func(site varNameSite) (bool, string) {
		if len(site.name) > maxLen {
			return true, fmt.Sprintf("Variable %s is longer than %d characters.", site.name, maxLen)
		}

		return false, ""
	})
}

func checkVarTooWordy(fc *FileContext) []report.Issue {
	maxWords := rcIntParam(fc, 4, "VariableNameChecker.maxWords")

	return checkVarNames(fc, func(site varNameSite) (bool, string) {
		if countCamelWords(site.name) > maxWords {
			return true, fmt.Sprintf("Variable %s is too wordy (more than %d words).", site.name, maxWords)
		}

		return false, ""
	})
}

func checkVarIsTemporary(fc *FileContext) []report.Issue {
	return checkVarNames(fc, func(site varNameSite) (bool, string) {
		if isTemporaryName(site.name) {
			return true, fmt.Sprintf("Variable %s could be named better.", site.name)
		}

		return false, ""
	})
}

func checkVarHasPrefixOrPostfix(fc *FileContext) []report.Issue {
	affixes := nameAffixesOf(fc, "VariableNameChecker", "Variable")

	return checkVarNames(fc, func(site varNameSite) (bool, string) {
		if affixes.in(site.name) {
			return true, fmt.Sprintf("Variable has prefix or postfix %s and could be named better.", site.name)
		}

		return false, ""
	})
}
