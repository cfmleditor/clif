package lint

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// knownParams is every rule parameter lint reads, as .cflintrc's "parameters"
// and .clif.json's linting.parameters spell it: a name not here changes
// nothing, which ConfigProblems and RCProblems say
// (TestEveryParameterReadIsKnown). Where two names mean one thing, the first
// is CFLint's own and the other the one the native rule first read.
var knownParams = map[string]bool{
	"ArgumentNameChecker.case":                   true,
	"ArgumentNameChecker.FlagArgumentNamePrefix": true,
	"ArgumentNameChecker.FlagArgumentNameSuffix": true,
	"ArgumentNameChecker.maxLength":              true,
	"ArgumentNameChecker.maxWords":               true,
	"ArgumentNameChecker.minLength":              true,
	"CFTagCaseChecker.PreferCase":                true,
	"ComplexBooleanExpressionChecker.max":        true,
	"ComponentLengthChecker.length":              true,
	"ComponentLengthChecker.maximum":             true,
	"ComponentNameChecker.case":                  true,
	"ComponentNameChecker.maxLength":             true,
	"ComponentNameChecker.maxWords":              true,
	"ComponentNameChecker.minLength":             true,
	"CSRF_MISSING_FORM_TOKEN.formHelpers":        true,
	"CSRF_MISSING_TOKEN.globalProtection":        true,
	"CSRF_MISSING_TOKEN.verifiers":               true,
	"CSRFChecker.formHelpers":                    true,
	"CSRFChecker.globalProtection":               true,
	"CSRFChecker.verifiers":                      true,
	"ExcessiveFunctionsChecker.maximum":          true,
	"FunctionLengthChecker.length":               true,
	"FunctionLengthChecker.maximum":              true,
	"GlobalLiteralChecker.ignoreWords":           true,
	"GlobalLiteralChecker.maximum":               true,
	"GlobalLiteralChecker.maxWarnings":           true,
	"HARDCODED_PERMISSION.attributes":            true,
	"HardcodedPermissionChecker.attributes":      true,
	"LiteralChecker.ignoreWords":                 true,
	"LiteralChecker.maximum":                     true,
	"LiteralChecker.maxOccurancesOfGlobal":       true,
	"LiteralChecker.maxOccurancesOfLocal":        true,
	"LiteralChecker.maxWarnings":                 true,
	"LocalLiteralChecker.ignoreWords":            true,
	"LocalLiteralChecker.maximum":                true,
	"LocalLiteralChecker.maxWarnings":            true,
	"MethodNameChecker.case":                     true,
	"MethodNameChecker.maxLength":                true,
	"MethodNameChecker.maxWords":                 true,
	"MethodNameChecker.minLength":                true,
	"QueryParamChecker.allowLineExpression":      true,
	"QueryParamChecker.allowVariableExpression":  true,
	"QueryParamChecker.inferSafeVariables":       true,
	"QueryParamChecker.trustedFunctions":         true,
	"SimpleComplexityChecker.maximum":            true,
	"SSRF_CFHTTP.requestReachableComponents":     true,
	"SSRFChecker.requestReachableComponents":     true,
	"TooManyArgumentsChecker.maximum":            true,
	"TooManyFunctionsChecker.maximum":            true,
	"VariableNameChecker.case":                   true,
	"VariableNameChecker.ExclusionList":          true,
	"VariableNameChecker.FlagVariableNamePrefix": true,
	"VariableNameChecker.FlagVariableNameSuffix": true,
	"VariableNameChecker.ignoreAllCapsInScopes":  true,
	"VariableNameChecker.ignorePrefixPostfixOn":  true,
	"VariableNameChecker.ignoreUpperCaseScopes":  true,
	"VariableNameChecker.maxLength":              true,
	"VariableNameChecker.maxWords":               true,
	"VariableNameChecker.minLength":              true,
}

// paramProblems is what is wrong with params, as messages: a name no rule
// reads, and a value the rule cannot use, which it takes for its default.
func paramProblems(params map[string]any) []string {
	var problems []string

	for _, name := range slices.Sorted(maps.Keys(params)) {
		if knownParams[name] {
			if wanted := paramWanted(name, params[name]); wanted != "" {
				problems = append(problems, fmt.Sprintf("sets %s to %s, which is not %s, so the default is used", name, paramShown(params[name]), wanted))
			}

			continue
		}

		problem := fmt.Sprintf("sets %s, which no rule reads", name)

		for known := range knownParams {
			if strings.EqualFold(known, strings.TrimSpace(name)) {
				problem = fmt.Sprintf("sets %s, which no rule reads: it is spelled %s", name, known)
			}
		}

		problems = append(problems, problem)
	}

	return problems
}

// paramWanted is what the parameter name takes, when v is no such value, or
// "". One set to nothing is not set.
func paramWanted(name string, v any) string {
	text := strings.TrimSpace(paramText(v))
	if v == nil || v == "" {
		return ""
	}

	_, last, _ := strings.Cut(name, ".")

	switch last {
	case "length", "maximum", "max", "maxLength", "minLength", "maxWords", "maxOccurancesOfGlobal", "maxOccurancesOfLocal":
		if n, err := strconv.Atoi(text); err != nil || n <= 0 {
			return "a whole number above 0"
		}
	case "maxWarnings":
		if _, err := strconv.Atoi(text); err != nil {
			return "a whole number"
		}
	case "case":
		if !strings.EqualFold(text, "camelCase") && !strings.EqualFold(text, "PascalCase") {
			return "camelCase or PascalCase"
		}
	case "PreferCase":
		if !strings.EqualFold(text, "lower") && !strings.EqualFold(text, "upper") {
			return "lower or upper"
		}
	case "globalProtection", "inferSafeVariables":
		if !strings.EqualFold(text, "true") && !strings.EqualFold(text, "false") {
			return "true or false"
		}
	}

	return ""
}

// paramShown is v as the config writes it, near enough.
func paramShown(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	return string(data)
}

// paramText is a parameter's value as text: a number or a boolean may be
// written with quotes, as CFLint's documentation does, or without.
func paramText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	}

	return ""
}

// firstParam is the value of the first of keys that is set, "" when none is.
func (c *RCConfig) firstParam(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(c.ParamString(key)); v != "" {
			return v
		}
	}

	return ""
}

// firstListParam is the list the first of keys that is set holds, and whether
// one is: an empty list is one that was set to nothing.
func (c *RCConfig) firstListParam(keys ...string) ([]string, bool) {
	if c == nil {
		return nil, false
	}

	for _, key := range keys {
		if _, ok := c.Parameters[key]; ok {
			return c.ParamList(key), true
		}
	}

	return nil, false
}

// rcIntParam is the number the first of keys that holds one above 0 sets.
func rcIntParam(fc *FileContext, fallback int, keys ...string) int {
	for _, key := range keys {
		if n, err := strconv.Atoi(strings.TrimSpace(fc.RC.ParamString(key))); err == nil && n > 0 {
			return n
		}
	}

	return fallback
}

// listHolds reports whether list names name, whatever its letter case.
func listHolds(list []string, name string) bool {
	return slices.ContainsFunc(list, func(e string) bool { return strings.EqualFold(e, name) })
}
