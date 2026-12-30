package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// A cborm service bound to an entity builds its finders on newCriteria():
//
//	array function getLatestEdits( … ) {
//		return newCriteria().createAlias( … ).when( …, function( c ){ … } ).list( max = arguments.max );
//	}
//
// and list() hands back an array of the entity, unless it is asked for a query
// (asQuery = true) or a stream. ContentBox's admin loops over what these
// return, and the loop variable had no type.

// returnsCriteriaList reports whether every return at fd's own level is a
// criteria list(): a chain on newCriteria() ending in .list( … ), or .list( … )
// on a local the function assigned newCriteria()… , asked for neither a query
// nor a stream.
func (r *Resolver) returnsCriteriaList(fd *parser.FunctionDef) bool {
	pr, tokens, open, end, ok := r.fnBody(fd)
	if !ok {
		return false
	}

	start := pr.FuncScopeAt(int(fd.Line)).Start
	found := false

	for i := open + 1; i < end; i++ {
		switch {
		case tokens[i].Kind == parser.TokLBrace:
			if closureBody(tokens, i) {
				if e := matchingBrace(tokens, i); e > 0 {
					i = e
				}
			}
		case tokens[i].Kind == parser.TokIdent && strings.EqualFold(tokens[i].Value, "return"):
			stop := statementEnd(tokens, i+1, end)
			// fnBody's token lines count from the function's first line.
			if !criteriaList(tokens[i+1:stop], pr.Assignments(), pr.Content, start, start+int(tokens[i].Line)) {
				return false
			}

			found = true
			i = stop
		}
	}

	return found
}

// statementEnd is the index of the ; ending the statement starting at from, of
// the } closing its block, or of the next statement when a line break ends it.
func statementEnd(tokens []parser.Token, from, end int) int {
	depth := 0

	for i := from; i < end; i++ {
		if depth == 0 && i > from && startsStatement(tokens, i) {
			return i
		}

		switch tokens[i].Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if depth == 0 {
				return i
			}

			depth--
		case parser.TokSemicolon:
			if depth == 0 {
				return i
			}
		default:
		}
	}

	return end
}

// criteriaList reports whether expr is a criteria list() call, its head
// newCriteria() or a local the function (from line start, before line)
// assigned one.
func criteriaList(expr []parser.Token, as []parser.Assignment, content string, start, line int) bool {
	if len(expr) < 4 || expr[len(expr)-1].Kind != parser.TokRParen {
		return false
	}

	open := lastCallOpen(expr)
	if open < 2 || expr[open-2].Kind != parser.TokDot || !strings.EqualFold(expr[open-1].Value, "list") {
		return false
	}

	args := strings.ToLower(producerText(expr[open+1 : len(expr)-1]))
	if strings.Contains(args, "asstream") || strings.Contains(strings.ReplaceAll(args, " ", ""), "asquery=true") {
		return false
	}

	head := expr[0]
	if head.Kind != parser.TokIdent {
		return false
	}

	if strings.EqualFold(head.Value, "newCriteria") {
		return len(expr) > 1 && expr[1].Kind == parser.TokLParen
	}

	rhs, _, ok := lastAssignment(as, content, head.Value, start, line)

	return ok && parser.HasPrefixFold(parser.JoinCalls(strings.TrimSpace(rhs)), "newcriteria(")
}

// lastCallOpen is the index of the ( opening the call whose ) ends expr.
func lastCallOpen(expr []parser.Token) int {
	depth := 0

	for i, e := range slices.Backward(expr) {
		switch e.Kind {
		case parser.TokRParen:
			depth++
		case parser.TokLParen:
			depth--
			if depth == 0 {
				return i
			}
		default:
		}
	}

	return -1
}

// criteriaReshapes are the builder's calls after which list() hands back
// something other than the entity: structs, a projection's columns, a stream.
var criteriaReshapes = []string{"asStruct", "asStream", "projection", "createSubcriteria"}

// chainElementAt is what each element of a chain of calls holds: a criteria
// query's entity, else what the chain's own collection holds.
func (r *Resolver) chainElementAt(receiver string, calls []chainCall, header, start, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int, leaf string) string {
	if comp := r.criteriaChainElement(receiver, calls, header, caller, pr, baseDir, depth, leaf); comp != "" {
		return comp
	}

	return r.collectionExpressionElementAt(receiver, calls, header, start, beforeByte, caller, pr, baseDir, depth, leaf)
}

// criteriaChainElement is the entity each element of an inline criteria query
// is, `service.newCriteria()….list( … )`: the one the service is bound to. It
// is "" for any other chain, and when a call in it, or in a when() callback,
// reshapes what the list holds.
func (r *Resolver) criteriaChainElement(receiver string, calls []chainCall, header int, caller string, pr *parser.ParseResult, baseDir string, depth int, leaf string) string {
	last := len(calls) - 1
	if last < 1 || !strings.EqualFold(calls[0].name, "newCriteria") || !strings.EqualFold(calls[last].name, "list") || !listsEntities(calls[last].args) {
		return ""
	}

	for _, c := range calls[1:last] {
		if !r.isBuilderMethod(c.name) {
			return ""
		}

		for _, reshape := range criteriaReshapes {
			if lex.IndexFold(c.name, reshape) >= 0 || lex.IndexFold(c.args, reshape) >= 0 {
				return ""
			}
		}
	}

	service := fileuri.Path(pr.URI)
	if receiver != "" && !strings.EqualFold(receiver, "this") && !strings.EqualFold(receiver, "variables") {
		service = r.collectionReceiver(receiver, header, caller, "newCriteria", pr, baseDir, leaf, depth)
	}

	if service == "" || strings.HasPrefix(service, "$") || r.ResolveFunc(service, "newCriteria", baseDir) == nil {
		return ""
	}

	entity := r.boundEntity(r.ComponentPath(service, baseDir))
	if entity == "" {
		return ""
	}

	return r.withSubclasses(r.ComponentPath(entity, baseDir))
}

// listsEntities reports whether a criteria list() called with args answers an
// array, as it does unless asked for a query or a stream. Only named arguments
// are read: asQuery is also the sixth positional one.
func listsEntities(args string) bool {
	pieces := producerSplit(producerTokens(args))
	if len(pieces) > 5 {
		return false
	}

	return lex.IndexFold(args, "asStream") < 0 && (lex.IndexFold(args, "asQuery") < 0 || asQueryFalseIn(strings.ToLower(args)))
}
