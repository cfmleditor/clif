package lint

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestNoHardcodedRegexpInProductionCode enforces the decision recorded in
// .ai/docs/LINT-DECISIONS.md: the parser, scanner, resolver, formatter and
// native linter use hand-written scanners rather than regexp. Only files that
// compile user-supplied regular expressions from configuration or CFML source
// may import "regexp".
func TestNoHardcodedRegexpInProductionCode(t *testing.T) {
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no caller")
	}

	root := filepath.Join(filepath.Dir(self), "..", "..")

	// Files permitted to import "regexp", each solely for user-supplied patterns.
	allowed := map[string]bool{
		filepath.Join(root, "internal", "lint", "rc.go"):                true, // .cflintrc exclude file patterns
		filepath.Join(root, "internal", "lint", "rules_queryparam.go"):  true, // QueryParamChecker allowVar / allowLine
		filepath.Join(root, "internal", "parser", "ast.go"):             true, // .clif.json componentResolvers regex matches
		filepath.Join(root, "internal", "parser", "mapping_sources.go"): true, // CFML reReplace / reReplaceNoCase evaluation
		filepath.Join(root, "internal", "resolve", "di.go"):             true, // DI transient / singleton patterns
	}

	checked := 0

	for _, dir := range []string{"internal", "cmd"} {
		base := filepath.Join(root, dir)

		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata" || d.Name() == "target" {
					return filepath.SkipDir
				}

				return nil
			}

			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}

			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}

			checked++

			if allowed[path] {
				return nil
			}

			for _, imp := range file.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err == nil && p == "regexp" {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("%s imports \"regexp\"; write a hand-written scanner instead (see .ai/docs/LINT-DECISIONS.md)", rel)
				}
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	if checked < 100 {
		t.Fatalf("checked %d files; the walk is not reaching the module", checked)
	}
}
