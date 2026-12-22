package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// Shorthands and reference implementations the tests use and the program does
// not, kept here so that the shipped code holds only what runs.

// before is the token n before the called name, or one of kind EOF.
func (c codeCall) before(n int) parser.Token {
	if c.at-n >= 0 {
		return c.tokens[c.at-n]
	}

	return parser.Token{Kind: parser.TokEOF}
}

// guardedByExistsCheck reports whether the call to funcName on variable at
// line (0-based) is made only after its containing code checked that the
// method exists.
func (r *Resolver) guardedByExistsCheck(pr *parser.ParseResult, variable, funcName string, line int) bool {
	return r.existsCheckGuarding(pr, variable, funcName, line) != ""
}

// budgetNow is the budget an insert would be held to, for tests.
func (c *textCache[T]) budgetNow() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.effectiveBudget()
}

// contentBeforeLine is strings.Join(strings.Split(content, "\n")[:n], "\n").
func contentBeforeLine(content string, n int) string {
	at, ok := lineOffset(content, n)
	if !ok {
		return content
	}

	if at == 0 {
		return ""
	}

	return content[:at-1]
}

// adjacent reports whether b is written straight after a.
func adjacent(a, b parser.Token) bool {
	return a.Offset+len(a.Value) == b.Offset
}

// spelledBefore is the index of the first of the tokens ending just before
// list[end] that spell text, as spells reads it.
func spelledBefore(list []parser.Token, end int, text string) (int, bool) {
	rest := text

	for k := end - 1; k >= 0 && rest != ""; k-- {
		v := list[k].Value
		if len(v) > len(rest) || !strings.EqualFold(rest[len(rest)-len(v):], v) {
			return 0, false
		}

		if rest = rest[:len(rest)-len(v)]; rest == "" {
			return k, true
		}
	}

	return 0, false
}

// scriptProducerMethods plans each script function the parse found in
// content (spans): the functions declared as statements and the named ones
// nested in their bodies, each with a body. Tag functions are planned from
// their tags, and a function assigned to a name has no plan. A nested
// function does not displace a declared one of its name, which is often the
// method of an inline component inside it. Individual method plans stay
// bounded even in large classes.
func scriptProducerMethods(content string, spans []parser.FunctionSpan, methods map[string]*producerMethod) {
	scriptProducerMethodsFrom(content, spans, nil, methods)
}

// These source plans carry no inferred types. Calls interpret them with their
// own arguments and application context; the byte-checked lexical cache owns
// the plans and refreshes them when a method changes.
func producerMethods(content string) map[string]*producerMethod {
	return newProducerPlans(content, parser.FunctionSpansOf("", content)).all()
}

// newProducerPlans is content's plans: its script functions' from the
// functions the parse found in it (spans, its FunctionSpans), its tag
// functions' from its tags.
func newProducerPlans(content string, spans []parser.FunctionSpan) *producerPlans {
	return newProducerPlansFrom(content, spans, nil)
}
