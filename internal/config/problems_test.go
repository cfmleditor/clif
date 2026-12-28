package config

import (
	"encoding/json"
	"os"
	"path/filepath"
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
		{`{"knownIssues": {"files": ["a.txt", {"file": "b.txt", "path": "b.txt"}]}}`, `"knownIssues.files.path" is not a setting`},
		{`{"formatting": {"scopeCase": "Upper"}}`, `"formatting.scopeCase" is "Upper", which is not one of upper, lower, leave`},
		{`{"cfmlEngine": "luce"}`, `"cfmlEngine" is "luce"`},
		{`{"frameworks": ["coldbx", "wheels"]}`, `names no preset called coldbx (known: `},
		{`{"knownIssues": {"scope": "all"}}`, `"knownIssues.scope" is "all", which is not one of open`},
		{`{"knownIssues": {"files": ["a", {"file": "b", "severity": "wrn"}]}}`, `"knownIssues.files[1].severity" is "wrn"`},
		{`{"knownIssues": {"files": [{"file": "b", "generate": "lnt"}]}}`, `"knownIssues.files[0].generate" is "lnt"`},
		{`{"knownIssues": {"files": [{"severity": "error"}]}}`, `names no "file"`},
		{`{"knownIssues": {"scope": "Workspace", "severity": "info", "files": [{"file": "b", "scope": "inherit", "generate": "cflint"}]}}`, ""},
		{`{"componentResolvers": [{"resolve": "a.b"}]}`, `"componentResolvers[0]" has no "match"`},
		{`{"componentResolvers": [{"match": "getX()"}]}`, `"componentResolvers[0]" has no "resolve"`},
		{`{"componentResolvers": [{"match": "get$1()", "resolve": "a.${2:lower}"}]}`, `but its "match" has no $2`},
		{`{"componentResolvers": [{"match": "(\\w+", "resolve": "a"}]}`, `is no regular expression`},
		{`{"componentResolvers": [{"call": {"function": "getBean"}, "resolve": "$1"}, {"match": "get$1($2)", "resolve": "${2}.${1:lower}"}, {"match": "x(\\w+)", "resolve": "a.$1", "prefix": "x"}]}`, ""},
		{`{"propertyResolvers": [{"match": "$1DAO", "resolve": "dao.$1"}]}`, `"propertyResolvers[0]" has no "attribute"`},
		{`{"formatting": {"lineWidth": 0}}`, `"formatting.lineWidth" is 0, and is ignored: the least it takes is 1`},
		{`{"formatting": {"paramBreakThreshold": 0, "attrBreakThreshold": 1}}`, ""},
		{`{"routes": {"controllers": [{"component": "c.${1}"}]}}`, `"routes.controllers[0]" needs`},
		{`{"routes": {"controllers": [{"component": "c.${one}", "method": "${2}"}]}}`, `${one} is not a segment`},
		{`{"routes": {"views": [{"path": "v/${1:lowr}.cfm"}]}}`, `unknown segment mode "lowr"`},
		{`{"routes": {"views": [{"ext": [".cfm"]}]}}`, `"routes.views[0]" has no "path"`},
		{`{"routes": {"controllers": [{"component": "c.${1}-${2-3:slash}", "method": "${3+:search}"}], "views": [{"longestDir": true}, {"path": "v/$x/${1}.cfm"}]}}`, ""},
		// encoding/json reads a key in any case, and the rest are left alone.
		{`{"Linting": {"ENABLED": true}, "$schema": "x", "//": "note", "_why": "note", "cfmlEngine": "ACF"}`, ""},
		// The keys of a map are the project's own.
		{`{"mappings": {"lib": "./lib"}, "linting": {"parameters": {"any": {"thing": 1}}}}`, ""},
		{`null`, ""},
	} {
		got := Problems([]byte(tc.config), "")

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

		if got := Problems(example, ""); len(got) > 0 {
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

// A folder that is not there, and an index pattern for no folder, were each
// ignored without saying so.
func TestProblemsNamesWhatIsNotThere(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "Lib", "tags"), 0o750); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ config, want string }{
		{`{"mappings": {"m": "lb"}}`, `"mappings.m" is "lb", and there is no such folder`},
		{`{"beanPaths": {"b": "./beans"}}`, `"beanPaths.b" is "./beans"`},
		{`{"workspacePaths": [".", "../nowhere-here"]}`, `"workspacePaths[1]" is "../nowhere-here"`},
		{`{"customTagPaths": ["Lib/tags", {"directory": "tags"}]}`, `"customTagPaths[1]" is "tags"`},
		{`{"mappings": {"/a": "Lib", "b": "lib/TAGS/", "c": "."}, "customTagPaths": ["Lib/tags"]}`, ""},
		{`{"workspacePaths": ["Lib"], "workspaceIndexGlobs": ["Lib/**/*.cfc", "./Lib/*.cfc", "Lib"]}`, ""},
		{`{"workspacePaths": ["Lib"], "workspaceIndexGlobs": ["**/*.cfc"]}`, `"workspaceIndexGlobs[0]" is "**/*.cfc", which does not start with`},
		{`{"workspaceIndexGlobs": ["Lib/**"]}`, `"workspaceIndexGlobs[0]"`},
	} {
		got := Problems([]byte(tc.config), dir)

		if tc.want == "" && len(got) > 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
			t.Errorf("%s: %q, want %q", tc.config, got, tc.want)
		}
	}
}
