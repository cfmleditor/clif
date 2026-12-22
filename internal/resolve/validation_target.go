package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// validationUDF reports whether closure is a cbvalidation `udf` constraint of
// this component:
//
//	this.constraints = { "slug" : { required : true, udf : function( value, target ){ … } } };
//
// cbvalidation calls it with the value and the object being validated, which is
// an instance of the component that declares the constraints. A udf any deeper
// (nested constraints, items) is given the nested value instead.
func validationUDF(pr *parser.ParseResult, closure *closureSpan) bool {
	assignments := pr.Assignments()

	for i := range assignments {
		a := &assignments[i]
		if a.Op != parser.AssignSet || !strings.EqualFold(a.Target, "this.constraints") || closure.functionFrom < a.Value[0] || closure.functionFrom >= a.Value[1] {
			continue
		}

		return fieldUDF(allTokens(pr.Content[a.Value[0]:closure.functionFrom]))
	}

	return false
}

// fieldUDF reports whether the tokens of a constraints struct, up to a value,
// end at the udf key of a field: `{ … field : { … udf :`.
func fieldUDF(before []parser.Token) bool {
	n := len(before)
	if n < 6 || before[n-1].Kind != parser.TokColon && before[n-1].Kind != parser.TokEquals || !strings.EqualFold(strings.Trim(before[n-2].Value, "\"'"), "udf") {
		return false
	}

	var open []parser.TokenKind

	for _, t := range before {
		switch t.Kind {
		case parser.TokLBrace, parser.TokLParen, parser.TokLBracket:
			open = append(open, t.Kind)
		case parser.TokRBrace, parser.TokRParen, parser.TokRBracket:
			if len(open) == 0 {
				return false
			}

			open = open[:len(open)-1]
		default:
		}
	}

	return before[0].Kind == parser.TokLBrace && len(open) == 2 && open[0] == parser.TokLBrace && open[1] == parser.TokLBrace
}
