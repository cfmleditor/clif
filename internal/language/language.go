// Package language provides tree-sitter language and parser setup for CFML grammars.
package language

import (
	"bytes"
	"fmt"
	"time"

	tree_sitter_cfml "github.com/cfmleditor/tree-sitter-cfml/bindings/go"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Grammar identifies which tree-sitter grammar to use.
type Grammar int

// Supported grammars.
const (
	CFML Grammar = iota
	CFScript
	CFQuery
)

// Language returns the tree-sitter Language for the given grammar.
func Language(g Grammar) *sitter.Language {
	switch g {
	case CFML:
		return sitter.NewLanguage(tree_sitter_cfml.LanguageCfml())
	case CFScript:
		return sitter.NewLanguage(tree_sitter_cfml.LanguageCfscript())
	case CFQuery:
		return sitter.NewLanguage(tree_sitter_cfml.LanguageCfquery())
	default:
		return nil
	}
}

// NewParser creates a tree-sitter parser configured for the given grammar.
// The caller must call Close() on the returned parser when done.
func NewParser(g Grammar) *sitter.Parser {
	// Checked here: SetLanguage dereferences a nil language, and a recovered
	// nil dereference can corrupt memory on Windows (golang/go#81238).
	lang := Language(g)
	if lang == nil {
		panic(fmt.Sprintf("tree-sitter: no %v grammar", g))
	}

	p := sitter.NewParser()

	// A panic, not an exit: this runs inside a request (formatting) whose
	// recovery fails that one request, where os.Exit took the language
	// server and every editor of a daemon with it.
	if err := p.SetLanguage(lang); err != nil {
		p.Close()
		panic(fmt.Sprintf("tree-sitter: cannot set the %v grammar: %v", g, err))
	}

	return p
}

// MaxParseTime bounds one tree-sitter parse. tree-sitter's parser never
// returned on a 3MB page of 200,000 nested <cfif> tags, and a format request
// or a workspace scan then held a core for good. The corpus's largest files
// parse in well under a second.
var MaxParseTime = 10 * time.Second

// maxUnclosedComments is how many more `<!---` than `--->` a source may hold
// and still be parsed. The grammar reads to the end of the file for each
// comment that never closes, so 6,000 of them took 5 seconds and 24,000 ran to
// MaxParseTime, and no file anyone wrote comes near.
const maxUnclosedComments = 1000

// Parse parses source code using the given grammar and returns the tree, or
// nil when the parse did not finish within MaxParseTime, or was not tried for
// the number of its unclosed comments. The caller must call Close() on the
// returned tree when done.
func Parse(g Grammar, src []byte, oldTree *sitter.Tree) *sitter.Tree {
	if bytes.Count(src, []byte("<!---"))-bytes.Count(src, []byte("--->")) > maxUnclosedComments {
		return nil
	}

	p := NewParser(g)
	defer p.Close()

	// The parser's own time limit, not ParseOptions.ProgressCallback:
	// go-tree-sitter (0.25.0) records the options in a process-wide table for
	// the callback to find and never removes them, so every parse given any
	// kept memory for as long as the process ran, which in the language server
	// is every keystroke that lints. At least a microsecond, since the library
	// reads zero as no limit.
	p.SetTimeoutMicros(uint64(max(1, MaxParseTime.Microseconds()))) //nolint:staticcheck // the replacement is what leaks

	length := len(src)

	return p.ParseWithOptions(func(i int, _ sitter.Point) []byte {
		if i < length {
			return src[i:]
		}

		return []byte{}
	}, oldTree, nil)
}
