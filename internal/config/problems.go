package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
)

// choices are the settings that take one of a few words, compared as written.
// Another word was read as one of these, or as unset, without saying so:
// "scopeCase": "Upper" wrote every scope in lower case.
var choices = map[string][]string{
	"formatting.parenSpacing":       {"pad", "tight"},
	"formatting.braceStyle":         {"same-line", "next-line"},
	"formatting.scopeCase":          {"upper", "lower", "leave"},
	"formatting.commaPosition":      {"after", "before"},
	"formatting.queryCommaPosition": {"after", "before", "preserve"},
}

// Problems is what a config file that parses still gets wrong: a key that is
// no setting, and so does nothing, a value its setting does not take, and a
// folder that is not there. Each says what it is about. dir is the file's
// directory, or "" to look for no folders. A key starting "$", "_" or "//" is left alone, as the
// ways JSON has of naming a schema or holding a comment.
func Problems(data []byte, dir string) []string {
	problems := valueProblems(data, dir)

	keyProblems(data, reflect.TypeFor[JSON](), "", &problems)

	return problems
}

func keyProblems(data []byte, typ reflect.Type, at string, problems *[]string) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}

	switch typ.Kind() {
	case reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(data, &items) != nil {
			return
		}

		for _, item := range items {
			keyProblems(item, typ.Elem(), at, problems)
		}
	case reflect.Struct:
		// A setting that also takes a bare string (KnownIssues) is no object
		// then, and has no keys to check.
		var object map[string]json.RawMessage
		if json.Unmarshal(data, &object) != nil {
			return
		}

		for _, key := range slices.Sorted(maps.Keys(object)) {
			name := strings.TrimPrefix(at+"."+key, ".")

			field, canonical, known := fieldFor(typ, key)
			if !known {
				if !strings.HasPrefix(key, "$") && !strings.HasPrefix(key, "_") && !strings.HasPrefix(key, "//") {
					*problems = append(*problems, fmt.Sprintf("%q is not a setting, so it does nothing", name))
				}

				continue
			}

			keyProblems(object[key], field, strings.TrimPrefix(at+"."+canonical, "."), problems)
		}
	case reflect.String:
		var value string
		if json.Unmarshal(data, &value) != nil || value == "" {
			return
		}

		if allowed := choices[at]; allowed != nil && !slices.Contains(allowed, value) {
			*problems = append(*problems, fmt.Sprintf("%q is %q, which is not one of %s", at, value, strings.Join(allowed, ", ")))
		}

		if at == "cfmlEngine" {
			if _, ok := NormalizeCFMLEngine(value); !ok {
				*problems = append(*problems, fmt.Sprintf("%q is %q, which is not one of %s, %s", at, value, EngineAdobe, EngineLucee))
			}
		}
	default:
	}
}

// fieldFor is the type and canonical JSON tag name of the field encoding/json
// would decode key into, which it matches whatever its case.
func fieldFor(typ reflect.Type, key string) (reflect.Type, string, bool) {
	for field := range typ.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name != "" && name != "-" && strings.EqualFold(name, key) {
			return field.Type, name, true
		}
	}

	return nil, "", false
}

var problemReporter atomic.Pointer[func(path, problem string)]

// ReportProblemsTo sets what is told each of the Problems of a config file a
// command uses. nil reports nothing.
func ReportProblemsTo(f func(path, problem string)) {
	if f == nil {
		problemReporter.Store(nil)

		return
	}

	problemReporter.Store(&f)
}

// ReportProblems tells the reporter ReportProblemsTo set, if any, the Problems
// of the config file at path, which holds data.
func ReportProblems(path string, data []byte) {
	r := problemReporter.Load()
	if r == nil {
		return
	}

	for _, p := range Problems(data, filepath.Dir(path)) {
		(*r)(path, p)
	}
}
