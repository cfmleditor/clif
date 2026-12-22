package lint

import (
	"path/filepath"

	"github.com/cfmleditor/clif/internal/parser"
)

// Shorthands and reference implementations the tests use and the program does
// not, kept here so that the shipped code holds only what runs.

// LoadRC resolves the effective .cflintrc for filePath by walking upward from
// filepath.Dir(filePath) until a config sets "inheritParent": false or the
// filesystem root is reached.
func LoadRC(filePath string) (*RCConfig, error) {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return nil, err
	}

	return LoadRCForDir(filepath.Dir(abs))
}

func newRequestSeeds(src string) *requestSeeds {
	return newRequestSeedsWithMasked(src, parser.BlankCFMLComments(src))
}

// ParseSuppressions extracts `@CFLintIgnore CODE1,CODE2` and
// `// cflint ignore:CODE1,CODE2` directives from content.
//
// Following CFLint's code-list rule, a code list stops at the first whitespace
// (so `@CFLintIgnore A, B` suppresses A only). A `// cflint ignore:` directive
// applies to the line it appears on; an `@CFLintIgnore` directive applies to
// its own line and the next non-blank line (or the entire file if placed before
// any code on line 1 or on the component header).
func ParseSuppressions(content string) *LineSuppressions {
	return ParseFileSuppressions("", content)
}
