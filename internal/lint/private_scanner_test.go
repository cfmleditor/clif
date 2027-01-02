package lint

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// readsSource is the functions of lint that look for quotes or comment openers
// themselves, each with why the shared readers do not serve.
var readsSource = map[string]string{
	"jsComment":                  "The shared readers for a script body.",
	"isJSQuote":                  "The shared readers for a script body.",
	"opensBlockComment":          "The shared readers for a script body.",
	"scanSQLBody":                "SQL's strings and comments are not CFML's.",
	"advanceSQLMarkup":           "SQL's strings and comments are not CFML's.",
	"skipSQLQuoted":              "SQL's strings and comments are not CFML's.",
	"findNextQuoteOrComment":     "Finds where to stop; the parser then reads what opens there.",
	"scanCFMLScriptTokens":       "Finds where to stop; the parser then reads what opens there.",
	"scanQueryBodyHashes":        "Finds where to stop; the parser then reads what opens there.",
	"scanHashXSS":                "Finds where to stop; the parser then reads what opens there.",
	"scanPoundExprs":             "Finds where to stop; the parser then reads what opens there.",
	"scanTagHashesForScope":      "Finds where to stop; the parser then reads what opens there.",
	"collectCustomTagReturnVars": "Finds where to stop; the parser then reads what opens there.",
	"scanMarkupTagsInChunk":      "Finds where to stop; the parser then reads what opens there.",
	"scanXSSOutputContexts":      "Finds where to stop; the parser then reads what opens there.",
	"classifyOccurrence":         "Looks at the quotes around a name, or a quoted argument next to one.",
	"variablesWrites":            "Looks at the quotes around a name, or a quoted argument next to one.",
	"literalAssignmentsMasked":   "Looks at the quotes around a name, or a quoted argument next to one.",
	"hasScriptInclude":           "Looks at the quotes around a name, or a quoted argument next to one.",
	"findUnscopedDefined":        "Looks at the quotes around a name, or a quoted argument next to one.",
	"findUnscopedParams":         "Looks at the quotes around a name, or a quoted argument next to one.",
	"findSelfRequestRefs":        "Looks at the quotes around a name, or a quoted argument next to one.",
	"unquoteCFMLString":          "Asks what one literal holds, not where code ends.",
	"unquoteSimpleLiteral":       "Asks what one literal holds, not where code ends.",
	"maskHasUppercaseD":          "Asks what one literal holds, not where code ends.",
	"safeExpr":                   "Asks what one literal holds, not where code ends.",
	"safeBuiltinValue":           "Asks what one literal holds, not where code ends.",
	"urlPrefixLocksHost":         "Asks what one literal holds, not where code ends.",
	"leadingJSStringPrefix":      "Asks what one literal holds, not where code ends.",
	"classifyAttrXSSContext":     "Asks what one literal holds, not where code ends.",
	"lastComment":                "Looks backwards for a doc comment.",
	"ParseFileSuppressions":      "Looks for a directive inside a comment.",
	"parseMultilineBlockIgnores": "Looks for a directive inside a comment; the parser reads where each ends.",
	"findFormActionPage":         "Held by a test to the regular expression it replaced.",
	"extractIdentRefs":           "Also reads attribute values, where `//` is text (parser.SkipOpaque would take it for a comment).",
	"literalBytes":               "Not yet moved: its own reading of the strings in one expression.",
	"containsQuotedFold":         "Not yet moved: its own reading of the strings in one expression.",
	"onlyLiterals":               "Not yet moved: its own reading of the strings in one expression.",
	"splitStructEntry":           "Not yet moved: its own reading of the strings in one expression.",
	"blankCFML":                  "Only asks whether there is a comment to blank.",
	"blankHTMLBetween":           "Only asks whether a comment starts here; the parser reads where it ends.",
	"hashed":                     "Only asks whether the text holds a comment or a #.",
	"opaqueOver":                 "Asks whether a quote of a markup line opens a string, which the parser leaves to its caller.",
}

// TestLintGrowsNoPrivateScanner fails when a function of lint starts reading
// quotes or comments for itself. Each helper that once did had its own idea of
// where a string or a comment ends, and they disagreed (#635). Use
// parser.SkipOpaque, CFMLStringEnd, HashExprEnd, ClosingParen, ReadMarkupTag
// or the parser's scanner; jsComment and jsLiteral for a script body.
func TestLintGrowsNoPrivateScanner(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}

	fset := token.NewFileSet()

	var found []string

	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}

		file, err := parser.ParseFile(fset, e.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}

		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && readsQuotesOrComments(fn) {
				found = append(found, fn.Name.Name)
			}
		}
	}

	for _, name := range found {
		if readsSource[name] == "" {
			t.Errorf("%s reads quotes or comments itself; use the parser's readers, or say in readsSource why it cannot", name)
		}
	}

	for name := range readsSource {
		if !slices.Contains(found, name) {
			t.Errorf("readsSource lists %s, which no longer does; remove it", name)
		}
	}
}

// readsQuotesOrComments reports whether fn compares a byte with a quote, or
// searches for a comment's opener.
func readsQuotesOrComments(fn *ast.FuncDecl) bool {
	found := false

	quote := func(e ast.Expr) bool {
		lit, ok := e.(*ast.BasicLit)

		return ok && lit.Kind == token.CHAR && (lit.Value == `'"'` || lit.Value == `'\''`)
	}

	ast.Inspect(fn, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			found = found || (n.Op == token.EQL || n.Op == token.NEQ) && (quote(n.X) || quote(n.Y))
		case *ast.CaseClause:
			found = found || slices.ContainsFunc(n.List, quote)
		case *ast.SelectorExpr:
			found = found || n.Sel.Name == "IsQuote" || n.Sel.Name == "ClosingQuote"
		case *ast.BasicLit:
			if n.Kind == token.STRING {
				s, err := strconv.Unquote(n.Value)
				found = found || err == nil && (s == "<!--" || s == "<!---" || s == "/*" || s == "--->")
			}
		}

		return true
	})

	return found
}
