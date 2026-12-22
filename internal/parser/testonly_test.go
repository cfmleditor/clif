package parser

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
)

// Shorthands and reference implementations the tests use and the program does
// not, kept here so that the shipped code holds only what runs.

// nameRangeAt locates name at byte offset in src on the given 0-based line,
// returning UTF-16 start and end columns on that line.
func nameRangeAt(src string, offset, line int, name string) (nameLine, nameCol, nameEndCol uint32) {
	if offset < 0 || offset > len(src) || name == "" || strings.IndexByte(name, '\n') >= 0 {
		return 0, 0, 0
	}

	lineStart := strings.LastIndexByte(src[:offset], '\n') + 1
	col := lex.UTF16Len(src[lineStart:offset])

	return conv.Uint32(line), conv.Uint32(col), conv.Uint32(col + lex.UTF16Len(name))
}

// size is how many answers the memo holds.
func (m *resolverMemo) size() int {
	n := 0

	for i := range m.shards {
		m.shards[i].mu.RLock()
		n += len(m.shards[i].answers)
		m.shards[i].mu.RUnlock()
	}

	return n
}

// ParseComponentRefs extracts component references from source content: a
// shallow parse's ComponentRefs, in line order.
func ParseComponentRefs(fileURI uri.URI, content string) []ComponentRef {
	refs := ParseWithOptions(fileURI, content, &ParseOptions{Shallow: true}).ComponentRefs
	slices.SortStableFunc(refs, func(a, b ComponentRef) int { return cmp.Compare(a.Line, b.Line) })

	return refs
}

// GlobalVars returns this.x and variables.x names declared outside any function.
func GlobalVars(content string) []string {
	allVars := ParseVars(content)
	seen := make(map[string]bool)

	var names []string

	for _, v := range allVars {
		if v.FuncStart != -1 {
			continue
		}

		switch v.Scope {
		case ScopeVariables, ScopeThis:
			if !seen[v.Name] {
				seen[v.Name] = true

				names = append(names, v.Name)
			}
		default:
			// Every other scope is not a file-level name.
		}
	}

	return names
}

// FindFuncScopes returns function line ranges in the content: the Scopes of
// a shallow parse that reads nothing else (ParseOptions.ScopesOnly).
func FindFuncScopes(content string) []FuncScope {
	return ParseWithOptions("", content, &ParseOptions{Shallow: true, ScopesOnly: true}).Scopes
}

func newKeyTable() *keyTable {
	return newKeyTableCap(8)
}

func newExpressionEnds(src string) *expressionEnds {
	return newExpressionEndsFrom(src, tokenize(src))
}

// newExpressionEndsFrom is newExpressionEnds from src's tokens.
func newExpressionEndsFrom(src string, toks []Token) *expressionEnds {
	e := &expressionEnds{}
	e.fill(src, toks)

	return e
}

// closingToken is the index of the bracket closing the one at tokens[i], or -1.
func closingToken(tokens []Token, i int) int {
	depth := 0

	for j := i; j < len(tokens); j++ {
		switch tokens[j].Kind {
		case TokLParen, TokLBracket, TokLBrace:
			depth++
		case TokRParen, TokRBracket, TokRBrace:
			depth--
			if depth == 0 {
				return j
			}
		default:
		}
	}

	return -1
}

// CustomTagCallAt is the custom tag call whose name or path the 0-based line
// and byte column are on.
func CustomTagCallAt(content string, line, char int, prefixes []string) (CustomTagCall, bool) {
	return FindCustomTagCall(CustomTagCalls(content, prefixes), content, line, char)
}

// QueryColumns is the columns of the query variable name, as the last place
// before offset before that gives it one declares them: a <cfquery name="…">
// whose SELECT lists them, `name = queryNew( "a,b" )`, or
// `name = queryExecute( "SELECT a, b FROM t" )`. ok is false when no such
// declaration is found, or the one found cannot say (`SELECT *`, a list
// written with CF tags or `#…#`). A column the declaration names with an
// expression it cannot read, `count(*)` with no alias, is left out of a list
// that is otherwise known.
func QueryColumns(content, name string, before int) (columns []string, ok bool) {
	// Dot completion asks on every `.`: a file that declares no query cannot
	// have this one, and the tag search and tokenize below are passes over it.
	if !MayDeclareQueryNamed(content, unscoped(name)) {
		return nil, false
	}

	return DeclaredQueryColumns(content, name, before, nil)
}

// ParseApplicationMappings extracts this.mappings from Application.cfc content.
// appDir is the directory containing Application.cfc, used to resolve relative paths.
// Returns a map of mapping key (without leading /) to absolute directory path.
func ParseApplicationMappings(content string, appDir string) map[string]string {
	s := &mappingSourceState{mappings: map[string]string{}, env: map[string]string{}, base: filepath.Join(appDir, "Application.cfc")}
	s.content(content, s.base, 0)

	if len(s.mappings) == 0 {
		return nil
	}

	return s.mappings
}
