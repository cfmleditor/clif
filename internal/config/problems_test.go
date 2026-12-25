package config

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/testutil"
)

// A setting misspelled, or given a word it does not take, was ignored without
// saying so.
func TestProblems(t *testing.T) {
	for _, tc := range []struct{ config, want string }{
		{`{"lintng": {"enabled": true}}`, `"lintng" is not a setting`},
		{`{"check": {"check": ["unresolved"]}}`, `"check.check" is not a setting`},
		{`{"knownIssues": {"files": ["a.txt", {"path": "b.txt"}]}}`, `"knownIssues.files.path" is not a setting`},
		{`{"formatting": {"scopeCase": "Upper"}}`, `"formatting.scopeCase" is "Upper", which is not one of upper, lower, leave`},
		{`{"cfmlEngine": "luce"}`, `"cfmlEngine" is "luce"`},
		// encoding/json reads a key in any case, and the rest are left alone.
		{`{"Linting": {"ENABLED": true}, "$schema": "x", "//": "note", "_why": "note", "cfmlEngine": "ACF"}`, ""},
		// The keys of a map are the project's own.
		{`{"mappings": {"lib": "./lib"}, "linting": {"parameters": {"any": {"thing": 1}}}}`, ""},
		{`null`, ""},
	} {
		got := Problems([]byte(tc.config))

		if tc.want == "" && len(got) > 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
			t.Errorf("%s: %q, want %q", tc.config, got, tc.want)
		}
	}
}

// What the README shows has no problems, so a value it documents cannot be
// missing from choices.
func TestReadmeExamplesHaveNoProblems(t *testing.T) {
	readme, err := os.ReadFile(testutil.Testdata("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}

	checked := 0

	for _, block := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllSubmatch(readme, -1) {
		var object map[string]json.RawMessage

		example := block[1]
		if json.Unmarshal(example, &object) != nil {
			// Many show one key alone.
			example = []byte("{" + strings.TrimSuffix(strings.TrimSpace(string(example)), ",") + "}")
			if json.Unmarshal(example, &object) != nil {
				continue
			}
		}

		// Other tools' files are shown too: a config names a block of ours.
		if !slices.ContainsFunc([]string{"workspaceName", "formatting", "linting", "knownIssues", "check", "features", "completions", "docBlock", "references", "mappings", "frameworks", "componentResolvers", "codemap", "routes", "customTagPaths", "startupFiles"}, func(k string) bool { return object[k] != nil }) {
			continue
		}

		checked++

		if got := Problems(example); len(got) > 0 {
			t.Errorf("%s\n%q", example, got)
		}
	}

	if checked < 10 {
		t.Errorf("only %d examples checked", checked)
	}

	// The word each choice's table row lists is one it takes.
	for at, allowed := range choices {
		_, key, _ := strings.Cut(at, ".")

		row := regexp.MustCompile("(?m)^\\| `" + key + "` \\|.*$").Find(readme)
		for _, word := range allowed {
			if !strings.Contains(string(row), `"`+word+`"`) {
				t.Errorf("README's row for %s does not list %q", key, word)
			}
		}
	}
}
