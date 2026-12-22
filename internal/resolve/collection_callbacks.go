package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/nativetype"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// Admit literal entityLoad array forms: name alone, a filter struct, and an
// explicit false unique flag. Dynamic names/options and single-entity results
// do not establish a collection. Require indexed ORM metadata, not a basename.
func (r *Resolver) loadedEntityElement(arguments, baseDir string) string {
	pieces := producerSplit(producerTokens(arguments))
	if len(pieces) < 1 || len(pieces) > 3 || len(pieces[0]) != 1 || pieces[0][0].Kind != parser.TokString || strings.Contains(pieces[0][0].Value, "#") {
		return ""
	}

	if len(pieces) > 1 {
		filter := pieces[1]
		if len(filter) < 2 || filter[0].Kind != parser.TokLBrace || producerGroupEnd(filter, 0, parser.TokLBrace, parser.TokRBrace) != len(filter)-1 {
			return ""
		}
	}

	if len(pieces) == 3 && (len(pieces[2]) != 1 || !strings.EqualFold(pieces[2][0].Value, "false")) {
		return ""
	}

	return r.withSubclasses(r.nearestEntity(strings.Trim(pieces[0][0].Value, "\"'"), baseDir))
}

// queriedEntityElement is the entity a literal ormExecuteQuery() returns an array
// of. Only the one-argument form and the one with a struct or array of
// parameters are admitted: a boolean second or third argument asks for a single
// entity (`unique`), and a computed query names nothing. Indexed ORM metadata is
// required, as for entityLoad.
func (r *Resolver) queriedEntityElement(arguments, baseDir string) string {
	pieces := producerSplit(producerTokens(arguments))
	if len(pieces) < 1 || len(pieces) > 2 || len(pieces[0]) != 1 || pieces[0][0].Kind != parser.TokString {
		return ""
	}

	if len(pieces) == 2 {
		params := pieces[1]
		if len(params) < 2 || params[0].Kind != parser.TokLBrace && params[0].Kind != parser.TokLBracket {
			return ""
		}
	}

	query := strings.Trim(pieces[0][0].Value, "\"'")

	// A computed part (`WHERE #column# = :id`) is evaluated before the query
	// is sent, so it changes the entity only if it is in the FROM clause: the
	// entity is read from the text before the first one, and must end in a
	// space there, since the computed part could continue a name.
	if hash := strings.IndexByte(query, '#'); hash >= 0 {
		if hash == 0 || !lex.IsRegexpSpace(query[hash-1]) {
			return ""
		}

		query = query[:hash]
	}

	// A literal HQL query that returns the entities it selects from: `FROM
	// Booking WHERE …`, or `SELECT b FROM Booking b …`. A projection (`SELECT
	// b.name`), a join, which returns tuples, and a second entity in the FROM
	// list are not matched.
	selected, entity, alias, ok := hqlEntityHeader(query)
	if !ok {
		return ""
	}

	// `select x from Entity y` returns the entity only when x is its alias.
	if selected != "" && !strings.EqualFold(selected, alias) {
		return ""
	}

	// The keywords are found whatever whitespace, a line break included,
	// surrounds them.
	if hqlHasJoin(pieces[0][0].Value) || strings.Contains(hqlBeforeWhere(pieces[0][0].Value), ",") {
		return ""
	}

	return r.withSubclasses(r.nearestEntity(entity, baseDir))
}

// Collection callbacks have different invocation layouts: array item/index/array,
// struct key/value/struct, and query row/index/query. Never infer a value type
// from a callback method name alone. Erased array items and struct values remain
// unknown; ORM element metadata can establish an array item independently.
func (r *Resolver) collectionCallbackElement(provider *parser.CallSite, closure *closureSpan, parameter int, pr *parser.ParseResult, baseDir string, ctx lookupCtx) string {
	if provider.Variable == "" && len(provider.Chain) == 0 && provider.Component != "$any" {
		return r.globalCollectionCallbackElement(provider, closure, parameter, pr, baseDir)
	}

	reduce := false

	switch strings.ToLower(provider.FuncName) {
	case "each", "filter", "map", "some", "every":
	case "reduce", "reduceright":
		reduce = true
	default:
		return ""
	}

	tokens := allTokens(pr.Content[provider.StartByte:provider.EndByte])
	if len(tokens) < 3 || tokens[1].Kind != parser.TokLParen {
		return ""
	}

	pieces := producerSplit(tokens[2 : len(tokens)-1])
	if len(pieces) == 0 || len(pieces[0]) == 0 || int(provider.StartByte)+pieces[0][0].Offset != closure.functionFrom {
		return ""
	}

	expression := ""
	if provider.HasSpan {
		expression = receiverExprBeforeDot(r.owner().fileTokens(pr), pr.Content, int(provider.StartByte))
	}

	if expression == "" && provider.Variable != "" {
		expression = callbackCollectionExpression(provider)
	}

	beforeByte := 0
	if provider.HasSpan {
		beforeByte = int(provider.StartByte)
	}

	if reduce {
		if expression != "" && r.isCustomCollectionMethod(expression, provider.FuncName, int(provider.Line), provider.Caller, pr, baseDir, "", ctx.depth) {
			return ""
		}

		if parameter == 0 {
			return r.reduceInitialFromPieces(pieces, 1, provider.Line, beforeByte, provider.Caller, pr, baseDir, ctx.depth)
		}
	}

	// In reduce(cb, init), parameter 0 is the accumulator, shifting the
	// collection item/key/value/index/collection parameters right by one.
	elemParam := parameter
	if reduce {
		elemParam = parameter - 1
	}

	if (elemParam == 0 || elemParam == 1) && expression != "" {
		start := 0
		if scope, ok := enclosingScope(pr, provider.Line); ok {
			start = scope.Start
		}

		if elemParam == 0 {
			if element := r.elementOfAt(expression, int(provider.Line), start, beforeByte, provider.Caller, pr, baseDir, 0, ""); element != "" {
				return element
			}
		} else if value := r.structCollectionValue(expression, int(provider.Line), start, provider.Caller, pr, baseDir, 0, ""); value != "" {
			return value
		} else if value := r.localStructMapElement(expression, provider.Caller, pr, baseDir, 0); value != "" {
			return value
		}
	}

	if provider.Variable == "" {
		return ""
	}

	// A guessed collection family cannot establish callback ownership: a guessed
	// array's index could actually be a struct's CFC value. Preserve that unknown
	// instead of promoting a receiver-family assumption to an invocation contract.
	key := SpeculativeReceiver{File: fileuri.Path(pr.URI), Caller: provider.Caller, Variable: strings.ToLower(provider.Variable)}
	if r.SpeculativeReceivers[key] != "" {
		return ""
	}

	component, _ := r.receiverComponentD(provider.Variable, provider.Line, provider.Caller, provider.FuncName, pr, baseDir, nil, lookupCtx{depth: ctx.depth + 1, call: provider, callers: ctx.callers})
	if component == "" {
		return ""
	}

	component, _, _, done := r.walkHops(component, "", provider, pr, baseDir, nil)
	if done {
		return ""
	}

	return nativeCallbackParameter(component, elemParam)
}

func nativeCallbackParameter(component string, parameter int) string {
	switch component {
	case nativetype.Type("array"):
		switch parameter {
		case 1:
			return nativetype.Type("numeric")
		case 2:
			return component
		}
	case nativetype.Type("struct"):
		switch parameter {
		case 0:
			return nativetype.Type("string")
		case 2:
			return component
		}
	case nativetype.Type("query"), "$builtin.querynew", "$builtin.queryexecute":
		switch parameter {
		case 0:
			return nativetype.Type("struct")
		case 1:
			return nativetype.Type("numeric")
		case 2:
			return component
		}
	}

	return ""
}

// Only an unshadowed global builtin establishes this invocation layout. The
// array's item still needs independent element evidence; API-required key, row,
// index and collection arguments do not need a guess about the input's contents.
func (r *Resolver) globalCollectionCallbackElement(provider *parser.CallSite, closure *closureSpan, parameter int, pr *parser.ParseResult, baseDir string) string {
	if len(provider.Chain) > 0 || pr.Declares(provider.FuncName) || r.bareFunc(provider.FuncName, pr, baseDir, provider.Caller) != nil {
		return ""
	}

	family := collectionBuiltin(provider.FuncName)
	reduce := isGlobalReduceBuiltin(provider.FuncName)

	if family == "" && !reduce {
		return ""
	}

	tokens := allTokens(pr.Content[provider.StartByte:provider.EndByte])
	if len(tokens) < 3 || tokens[1].Kind != parser.TokLParen {
		return ""
	}

	pieces := producerSplit(tokens[2 : len(tokens)-1])
	if len(pieces) < 2 || len(pieces[1]) == 0 || int(provider.StartByte)+pieces[1][0].Offset != closure.functionFrom {
		return ""
	}

	beforeByte := 0
	if provider.HasSpan {
		beforeByte = int(provider.StartByte)
	}

	if reduce && parameter == 0 {
		return r.reduceInitialFromPieces(pieces, 2, provider.Line, beforeByte, provider.Caller, pr, baseDir, 0)
	}

	elemParam := parameter
	if reduce {
		elemParam = parameter - 1
	}

	if family == "array" && elemParam == 0 {
		start := 0
		if scope, ok := enclosingScope(pr, provider.Line); ok {
			start = scope.Start
		}

		return r.elementOfAt(producerText(pieces[0]), int(provider.Line), start, beforeByte, provider.Caller, pr, baseDir, 0, "")
	}

	if family == "struct" && elemParam == 1 {
		start := 0
		if scope, ok := enclosingScope(pr, provider.Line); ok {
			start = scope.Start
		}

		return r.structCollectionValue(producerText(pieces[0]), int(provider.Line), start, provider.Caller, pr, baseDir, 0, "")
	}

	if family == "" {
		return ""
	}

	return nativeCallbackParameter(nativetype.Type(family), elemParam)
}

func collectionBuiltin(name string) string {
	name = strings.ToLower(name)
	for _, family := range []string{"array", "struct", "query"} {
		if method, ok := strings.CutPrefix(name, family); ok {
			switch method {
			case "each", "filter", "map", "some", "every", "reduce", "reduceright":
				return family
			}
		}
	}

	return ""
}
