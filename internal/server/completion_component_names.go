// Where a component is named outside createObject and a tag's attributes: after `new`, in a script component's header, as a type.

package server

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// componentKindNames are the names that are no component's a context takes.
var componentKindNames = map[componentPathKind][]string{
	componentPathType: {
		"any", "array", "binary", "boolean", "component", "date", "function", "guid",
		"numeric", "query", "string", "struct", "uuid", "variableName", "void", "xml",
	},
	componentPathObject: {"component", "java", "webservice", "com", "corba", ".NET"},
}

// isExpressionTag reports whether what follows a tag's name is an expression.
func isExpressionTag(name string) bool {
	switch name {
	case "cfset", "cfif", "cfelseif", "cfreturn":
		return true
	default:
		return false
	}
}

// componentNameContext is the component name being typed at the cursor, where
// the code around it takes one: after `new`, as the value of a script
// component's `extends` or `implements`, as the type of an argument or the
// result of a function, and in isInstanceOf's second argument.
func componentNameContext(content string, line, char int, cc *completionContext) componentPathCtx {
	off := cursorOffset(content, line, char)

	start := off
	for start > 0 && (lex.IsWord(content[start-1]) || content[start-1] == '.') {
		start--
	}

	ctx := componentPathCtx{prefix: content[start:off], quoteStart: char - (off - start)}

	const maxLookback = 2048

	// The statement or tag around the cursor, up to the name.
	before := content[max(0, start-maxLookback):start]
	if i := strings.LastIndexAny(before, ";{}<"); i >= 0 {
		before = before[i+1:]
	}

	value := strings.TrimRight(before, " \t\r\n")
	quoted := strings.HasSuffix(before, `"`) || strings.HasSuffix(before, "'")

	if quoted {
		value = strings.TrimRight(before[:len(before)-1], " \t\r\n")
	}

	// In script, by the parse: with no ';' to end them, before holds earlier
	// lines, whose comments have apostrophes.
	script := cc.inScriptRegion

	inString := !cc.inScriptCode
	if !script {
		_, inString = openQuotePrefix(before)
	}

	switch {
	case script && inheritsAt(before):
		ctx.kind = componentPathCFC
	case inString != quoted:
	case wordAtEnd(value) == "new" && !strings.HasSuffix(value[:len(value)-len("new")], "."):
		ctx.kind = componentPathCFC
	case script && !quoted && importAt(value):
		ctx.kind = componentPathCFC
	case quoted:
		if strings.HasSuffix(value, ",") && openCallAt(value) == "isinstanceof" {
			ctx.kind = componentPathCFC
		}
	case script && typeAt(value):
		ctx.kind = componentPathType
	}

	return ctx
}

// importAt reports whether text ends with the `import` a statement starts with.
func importAt(text string) bool {
	return wordAtEnd(text) == "import" &&
		strings.TrimSpace(text[strings.LastIndexAny(text, "\n>")+1:len(text)-len("import")]) == ""
}

// wordAtEnd is the word text ends with, in lower case.
func wordAtEnd(text string) string {
	start := len(text)
	for start > 0 && lex.IsWord(text[start-1]) {
		start--
	}

	return strings.ToLower(text[start:])
}

// inheritsAt reports whether header, a statement up to the cursor, is that of a
// component whose `extends` or `implements` the cursor is in the value of.
func inheritsAt(header string) bool {
	var (
		sc         = parser.NewScriptScanner(header)
		component  bool
		prev, attr string
	)

	for tok := sc.NextSkipComments(); tok.Kind != parser.TokEOF; tok = sc.NextSkipComments() {
		word := ""

		switch tok.Kind {
		case parser.TokIdent:
			word = strings.ToLower(tok.Value)
			component = component || word == "component" || word == "interface"
			attr = ""
		case parser.TokEquals:
			attr = prev
		case parser.TokString:
			// The one still open is the cursor's.
			if tok.Offset+len(tok.Value) < len(header) || !openString(tok.Value) {
				attr = ""
			}
		default:
		}

		prev = word
	}

	return component && (attr == "extends" || attr == "implements")
}

// openString reports whether a string's text has no closing quote.
func openString(text string) bool {
	return len(text) < 2 || text[len(text)-1] != text[0]
}

// openCallAt is the name, in lower case, of the call text ends in the
// arguments of.
func openCallAt(text string) string {
	var stack []string

	sc := parser.NewScriptScanner(text)
	prev := parser.Token{}

	for tok := sc.NextSkipComments(); tok.Kind != parser.TokEOF; tok = sc.NextSkipComments() {
		switch tok.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			name := ""
			if tok.Kind == parser.TokLParen && prev.Kind == parser.TokIdent {
				name = strings.ToLower(prev.Value)
			}

			stack = append(stack, name)
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
		}

		prev = tok
	}

	if len(stack) == 0 {
		return ""
	}

	return stack[len(stack)-1]
}

// typeAt reports whether a type may follow text, a statement up to the cursor:
// that of a function's result, after its access, or of one of its arguments.
func typeAt(text string) bool {
	last := wordAtEnd(text)

	switch last {
	case "public", "private", "remote", "package":
		// `x.public` is no modifier, and a statement starts with one.
		words := strings.Fields(strings.ToLower(text))
		for _, w := range words {
			switch w {
			case "public", "private", "remote", "package", "static", "final", "abstract":
			default:
				return false
			}
		}

		return true
	case "", "required":
	default:
		return false
	}

	if last == "" && !strings.HasSuffix(text, "(") && !strings.HasSuffix(text, ",") {
		return false
	}

	// Of the parameter list left open last, which `function` or
	// `function name` stands before.
	depth := 0

	for i := len(text) - 1; i >= 0; i-- {
		switch text[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth < 0 {
				head := strings.TrimRight(text[:i], " \t\r\n")
				if word := wordAtEnd(head); word == "function" {
					return true
				} else if word != "" {
					head = strings.TrimRight(head[:len(head)-len(word)], " \t\r\n")
				}

				return wordAtEnd(head) == "function"
			}
		}
	}

	return false
}
