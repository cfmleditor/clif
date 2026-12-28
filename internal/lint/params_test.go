package lint

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// lintWithParams is what rule reports for a component under params: the text
// each finding is about.
func lintWithParams(t *testing.T, rule, name, source string, params map[string]any) []string {
	t.Helper()

	runner := NewNativeRunner(nil, "", "")
	runner.SetConfigOverrides(ConfigOverrides{Includes: []string{rule}, Parameters: params})

	path := filepath.Join(t.TempDir(), name)

	run, err := runner.LintContent(context.Background(), []report.Source{{Path: path, Content: []byte(source)}})
	if err != nil {
		t.Fatal(err)
	}

	var found []string

	for i := range run.Issues {
		for j := range run.Issues[i].Locations {
			found = append(found, run.Issues[i].Locations[j].Variable)
		}
	}

	return found
}

func TestRuleParameters(t *testing.T) {
	functions := "component {\n" + strings.Repeat("function aName() {\n\n\n}\n", 3) + "}\n"
	literals := "component {\nfunction run() {\n" + strings.Repeat("a = 'red'; b = 'blue';\n", 9) + "}\n}\n"
	page := "component {\n" + strings.Repeat("a = 'red';\n", 9) + "}\n"
	names := "component {\nfunction Run( required any TotalCost, any lowName, any an_other ) {\nvar BigOne = 1; var little = 2;\n}\n}\n"
	affixes := "component {\nfunction run( any strName, any dtStart, any nameStr, any startDt ) {\nvar strOne = 1; var dtOne = 2; var oneDt = 3;\n}\n}\n"
	scopes := "component {\nfunction run() {\nvariables.COUNT = 1; session.USER = 2; SESSION.x = VARIABLES.y; URL.z = 1;\n}\n}\n"

	for _, tc := range []struct {
		rule, source string
		params       map[string]any
		want         string
	}{
		{"EXCESSIVE_FUNCTIONS", functions, nil, ""},
		{"EXCESSIVE_FUNCTIONS", functions, map[string]any{"TooManyFunctionsChecker.maximum": "2"}, "1 found"},
		{"EXCESSIVE_FUNCTIONS", functions, map[string]any{"ExcessiveFunctionsChecker.maximum": "2"}, "1 found"},
		{"EXCESSIVE_FUNCTIONS", functions, map[string]any{"TooManyFunctionsChecker.maximum": 2.0}, "1 found"},
		{"EXCESSIVE_FUNCTION_LENGTH", functions, map[string]any{"FunctionLengthChecker.length": "3"}, "3 found"},
		{"EXCESSIVE_FUNCTION_LENGTH", functions, map[string]any{"FunctionLengthChecker.maximum": "3"}, "3 found"},
		{"EXCESSIVE_COMPONENT_LENGTH", functions, map[string]any{"ComponentLengthChecker.length": "3"}, "1 found"},
		{"EXCESSIVE_COMPONENT_LENGTH", functions, map[string]any{"ComponentLengthChecker.maximum": "3"}, "1 found"},

		// Nine of each: five past the third are reported, unless told otherwise.
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", literals, nil, "10 found"},
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", literals, map[string]any{"LiteralChecker.maximum": "8"}, "2 found"},
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", literals, map[string]any{"LocalLiteralChecker.maximum": "8", "LiteralChecker.maximum": "2"}, "2 found"},
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", literals, map[string]any{"LiteralChecker.maxOccurancesOfLocal": "8"}, "2 found"},
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", literals, map[string]any{"LiteralChecker.maxWarnings": "-1"}, "12 found"},
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", literals, map[string]any{"LiteralChecker.maxWarnings": 1.0}, "2 found"},
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", literals, map[string]any{"LiteralChecker.ignoreWords": "Red"}, "5 found"},
		{"GLOBAL_LITERAL_VALUE_USED_TOO_OFTEN", page, nil, "5 found"},
		{"GLOBAL_LITERAL_VALUE_USED_TOO_OFTEN", page, map[string]any{"GlobalLiteralChecker.maximum": "8"}, "1 found"},

		{"ARGUMENT_INVALID_NAME", names, nil, "TotalCost"},
		{"ARGUMENT_INVALID_NAME", names, map[string]any{"ArgumentNameChecker.case": "PascalCase"}, "lowName"},
		{"METHOD_INVALID_NAME", names, nil, "Run"},
		{"METHOD_INVALID_NAME", names, map[string]any{"MethodNameChecker.case": "PascalCase"}, ""},
		{"VAR_INVALID_NAME", names, nil, "BigOne"},
		{"VAR_INVALID_NAME", names, map[string]any{"VariableNameChecker.case": "pascalcase"}, "little"},
		{"COMPONENT_INVALID_NAME", names, nil, ""},
		{"COMPONENT_INVALID_NAME", names, map[string]any{"ComponentNameChecker.case": "camelCase"}, "1 found"},

		{"ARGUMENT_HAS_PREFIX_OR_POSTFIX", affixes, nil, "strName nameStr"},
		{"ARGUMENT_HAS_PREFIX_OR_POSTFIX", affixes, map[string]any{"ArgumentNameChecker.FlagArgumentNamePrefix": "dt"}, "dtStart nameStr"},
		{"ARGUMENT_HAS_PREFIX_OR_POSTFIX", affixes, map[string]any{"ArgumentNameChecker.FlagArgumentNameSuffix": []any{"DT"}}, "strName startDt"},
		{"VAR_HAS_PREFIX_OR_POSTFIX", affixes, map[string]any{"VariableNameChecker.FlagVariableNamePrefix": "dt", "VariableNameChecker.FlagVariableNameSuffix": "dt"}, "dtOne oneDt"},
		{"VAR_HAS_PREFIX_OR_POSTFIX", affixes, nil, "strOne"},
		{"VAR_HAS_PREFIX_OR_POSTFIX", affixes, map[string]any{"VariableNameChecker.ignorePrefixPostfixOn": "STRone"}, ""},
		{"VAR_TOO_LONG", affixes, map[string]any{"VariableNameChecker.maxLength": 5.0}, "strOne"},
		{"VAR_TOO_LONG", affixes, map[string]any{"VariableNameChecker.maxLength": 5.0, "VariableNameChecker.ExclusionList": "x,strone"}, ""},

		{"VAR_ALLCAPS_NAME", scopes, nil, "USER"},
		{"VAR_ALLCAPS_NAME", scopes, map[string]any{"VariableNameChecker.ignoreAllCapsInScopes": "session"}, "COUNT"},
		{"SCOPE_ALLCAPS_NAME", scopes, nil, "VARIABLES"},
		{"SCOPE_ALLCAPS_NAME", scopes, map[string]any{"VariableNameChecker.ignoreUpperCaseScopes": "CGI,URL,variables"}, "SESSION"},
	} {
		found := lintWithParams(t, tc.rule, "MyThing.cfc", tc.source, tc.params)
		got := strings.Join(found, " ")

		if n, counted := strings.CutSuffix(tc.want, " found"); counted {
			if strconv.Itoa(len(found)) != n {
				t.Errorf("%s %v: %d findings, want %s", tc.rule, tc.params, len(found), n)
			}
		} else if got != tc.want {
			t.Errorf("%s %v: found %q, want %q", tc.rule, tc.params, got, tc.want)
		}
	}
}

// Words that name a type or an order, separators and cfqueryparam types are no
// magic values.
func TestLiteralsNoConstantMakesClearer(t *testing.T) {
	for _, word := range []string{"varchar", "|", " - ", "cf_sql_integer", "Boolean", "in"} {
		source := "component {\nfunction run() {\n" + strings.Repeat("a( '"+word+"' );\n", 5) + "}\n}\n"

		want := 0
		if word == "varchar" {
			want = 2
		}

		if got := lintWithParams(t, "LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", "A.cfc", source, nil); len(got) != want {
			t.Errorf("%q used five times: %d findings, want %d", word, len(got), want)
		}
	}
}

// Nor does a value the rule cannot use.
func TestAnUnusableParameterValueIsReported(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		want  string
	}{
		{"FunctionLengthChecker.length", "ten", `to "ten", which is not a whole number above 0`},
		{"TooManyFunctionsChecker.maximum", 0.0, "to 0, which is not a whole number above 0"},
		{"VariableNameChecker.maxLength", []any{5.0}, "to [5], which is not a whole number above 0"},
		{"VariableNameChecker.maxLength", " 30 ", ""},
		{"LiteralChecker.maxWarnings", "-1", ""},
		{"LiteralChecker.maxWarnings", "all", "which is not a whole number"},
		{"VariableNameChecker.case", "snake_case", "which is not camelCase or PascalCase"},
		{"VariableNameChecker.case", "pascalcase", ""},
		{"VariableNameChecker.case", "", ""},
		{"CFTagCaseChecker.PreferCase", "mixed", "which is not lower or upper"},
		{"QueryParamChecker.inferSafeVariables", false, ""},
		{"QueryParamChecker.inferSafeVariables", "no", "which is not true or false"},
		{"VariableNameChecker.ExclusionList", "a,b", ""},
	} {
		got := ConfigProblems("", ConfigOverrides{Parameters: map[string]any{tc.name: tc.value}})
		if tc.want == "" && len(got) > 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
			t.Errorf("%s = %v: %q, want %q", tc.name, tc.value, got, tc.want)
		}
	}
}

// A parameter no rule reads changes nothing, which must not pass in silence.
func TestAnUnknownParameterIsReported(t *testing.T) {
	params := map[string]any{"FunctionLengthChecker.length": "5", "FunctionLengthChecker.Length": "5", "FunctionLengthChecker.lines": 5.0}
	want := []string{
		"linting.parameters sets FunctionLengthChecker.Length, which no rule reads: it is spelled FunctionLengthChecker.length",
		"linting.parameters sets FunctionLengthChecker.lines, which no rule reads",
	}

	if got := ConfigProblems("", ConfigOverrides{Parameters: params}); !slices.Equal(got, want) {
		t.Errorf("ConfigProblems = %q, want %q", got, want)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(`{"inheritParent": false, "parameters": {"FunctionLengthChecker.lines": 5}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got := RCProblems([]string{filepath.Join(dir, "a.cfc")})
	if len(got) != 1 || !strings.HasSuffix(got[0], ": parameters sets FunctionLengthChecker.lines, which no rule reads") {
		t.Errorf("RCProblems = %q", got)
	}
}

func TestEveryParameterReadIsKnown(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}

	literal := regexp.MustCompile(`"([A-Za-z_]+(?:Checker|_[A-Z]+)\.[a-zA-Z]+)"`)
	suffix := regexp.MustCompile(`checker\s*\+\s*"\.([a-zA-Z]+)"`)
	named := map[string]bool{}

	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || file == "params.go" {
			continue
		}

		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		for _, m := range literal.FindAllStringSubmatch(string(src), -1) {
			named[m[1]] = true

			if !knownParams[m[1]] {
				t.Errorf("%s reads %s, which knownParams lacks", file, m[1])
			}
		}

		for _, m := range suffix.FindAllStringSubmatch(string(src), -1) {
			named["."+m[1]] = true
		}
	}

	for param := range knownParams {
		_, name, _ := strings.Cut(param, ".")
		if !named[param] && !named["."+name] && !strings.Contains(name, "Name") {
			t.Errorf("knownParams has %s, which nothing reads", param)
		}
	}
}
