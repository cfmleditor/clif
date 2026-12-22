package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerMetricsAndStructRules(DefaultRegistry)
}

func registerMetricsAndStructRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "EXCESSIVE_FUNCTIONS",
		DefaultSeverity: "WARNING",
		Check:           checkExcessiveFunctions,
	})
	reg.Register(Rule{
		Code:            "EXCESSIVE_ARGUMENTS",
		DefaultSeverity: "WARNING",
		Check:           checkExcessiveArguments,
	})
	reg.Register(Rule{
		Code:            "EXCESSIVE_COMPONENT_LENGTH",
		DefaultSeverity: "WARNING",
		Check:           checkExcessiveComponentLength,
	})
	reg.Register(Rule{
		Code:            "EXCESSIVE_FUNCTION_LENGTH",
		DefaultSeverity: "WARNING",
		Check:           checkExcessiveFunctionLength,
	})
	reg.Register(Rule{
		Code:            "FUNCTION_TOO_COMPLEX",
		DefaultSeverity: "WARNING",
		Check:           checkFunctionTooComplex,
	})
	reg.Register(Rule{
		Code:            "LOCAL_LITERAL_VALUE_USED_TOO_OFTEN",
		DefaultSeverity: "WARNING",
		Check:           checkLocalLiteralUsedTooOften,
	})
	reg.Register(Rule{
		Code:            "GLOBAL_LITERAL_VALUE_USED_TOO_OFTEN",
		DefaultSeverity: "WARNING",
		Check:           checkGlobalLiteralUsedTooOften,
	})
	reg.Register(Rule{
		Code:            "UNQUOTED_STRUCT_KEY",
		DefaultSeverity: "WARNING",
		Check:           checkUnquotedStructKey,
	})
	reg.Register(Rule{
		Code:            "STRUCT_ARRAY_NOTATION",
		DefaultSeverity: "WARNING",
		Check:           checkStructArrayNotation,
	})
	reg.Register(Rule{
		Code:            "PARSE_NOTHING",
		DefaultSeverity: "INFO",
		Check:           func(_ *FileContext) []report.Issue { return nil },
	})
}

func rcIntParam(fc *FileContext, key string, fallback int) int {
	if fc.RC == nil {
		return fallback
	}

	raw := strings.TrimSpace(fc.RC.ParamString(key))
	if raw == "" {
		return fallback
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}

	return n
}

func checkExcessiveFunctions(fc *FileContext) []report.Issue {
	maxFuncs := rcIntParam(fc, "ExcessiveFunctionsChecker.maximum", 10)
	count := len(fc.ParseResult().FunctionSpans())

	// Also count self-closing `<cffunction ... />` tags which FunctionSpans may skip.
	tagCount := 0

	for _, tag := range fc.Tags("cffunction") {
		if !tag.Close {
			tagCount++
		}
	}

	if tagCount > count {
		count = tagCount
	}

	if count > maxFuncs {
		return []report.Issue{fc.IssueAt(0, fmt.Sprintf("Component has too many functions (%d). Should be less than %d.", count, maxFuncs), "")}
	}

	return nil
}

func checkExcessiveArguments(fc *FileContext) []report.Issue {
	maxArgs := rcIntParam(fc, "TooManyArgumentsChecker.maximum", 10)
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]
		count := 0

		if sp.Params >= 0 {
			if pText := sp.ParamsText(src); pText != "" {
				a := &unusedFuncAnalysis{localSeen: map[string]bool{}, used: map[string]bool{}, paramNames: map[string]bool{}}
				collectUnusedScriptParams(pText, sp.Params+1, a)
				count = len(a.params)
			}
		} else {
			for _, tag := range parser.CFTags(sp.BodyText(src), "cfargument") {
				if !tag.Close {
					count++
				}
			}
		}

		if count > maxArgs {
			out = append(out, issueInFunc(fc, sp.Start, fmt.Sprintf("Function %s has too many arguments (%d). Should be less than %d.", sp.Name, count, maxArgs), sp.Name, sp.Name))
		}
	}

	return out
}

func checkExcessiveComponentLength(fc *FileContext) []report.Issue {
	maxLines := rcIntParam(fc, "ComponentLengthChecker.maximum", 500)
	lines := strings.Count(fc.Text(), "\n") + 1

	if lines > maxLines {
		return []report.Issue{fc.IssueAt(0, fmt.Sprintf("Component is too long (%d lines). Should be less than %d lines.", lines, maxLines), "")}
	}

	return nil
}

func checkExcessiveFunctionLength(fc *FileContext) []report.Issue {
	maxLines := rcIntParam(fc, "FunctionLengthChecker.maximum", 100)
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]
		if sp.Start < 0 || sp.End <= sp.Start {
			continue
		}

		lines := strings.Count(src[sp.Start:sp.End], "\n") + 1
		if lines > maxLines {
			out = append(out, issueInFunc(fc, sp.Start, fmt.Sprintf("Function %s is too long (%d lines). Should be less than %d lines.", sp.Name, lines, maxLines), sp.Name, sp.Name))
		}
	}

	return out
}

func checkFunctionTooComplex(fc *FileContext) []report.Issue {
	maxComplexity := rcIntParam(fc, "SimpleComplexityChecker.maximum", 10)
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]

		body := sp.BodyText(src)
		if body == "" {
			continue
		}

		c := computeFunctionComplexity(body, sp.Params >= 0)
		if c > maxComplexity {
			out = append(out, issueInFunc(fc, sp.Start, fmt.Sprintf("Function %s is too complex (%d). Consider breaking it down.", sp.Name, c), "", sp.Name))
		}
	}

	return out
}

func computeFunctionComplexity(body string, isScript bool) int {
	complexity := 1

	countScript := func(text string) {
		sc := parser.NewSourceScanner(text)

		var prev parser.Token

		for {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF {
				break
			}

			if tok.Kind == parser.TokIdent && prev.Kind != parser.TokDot {
				switch strings.ToLower(tok.Value) {
				case "if", "elseif", "case", "for", "while", "catch", "and", "or":
					complexity++
				}
			} else if tok.Kind == parser.TokOther && (tok.Value == "?" || tok.Value == "&&" || tok.Value == "||") {
				complexity++
			}

			prev = tok
		}
	}

	if isScript {
		countScript(body)

		return complexity
	}

	for _, r := range regionsAt(body, 0) {
		if r.Kind == parser.RegionScript {
			countScript(r.Text)
		}
	}

	for _, tag := range parser.CFTags(body, "cfif", "cfelseif", "cfcase", "cfloop", "cfcatch") {
		if !tag.Close {
			complexity++
		}
	}

	return complexity
}

var defaultIgnoredLiterals = map[string]bool{
	"":           true,
	"0":          true,
	"1":          true,
	"true":       true,
	"false":      true,
	"yes":        true,
	"no":         true,
	",":          true,
	".":          true,
	" ":          true,
	"asc":        true,
	"desc":       true,
	"numeric":    true,
	"text":       true,
	"textnocase": true,
}

func checkLocalLiteralUsedTooOften(fc *FileContext) []report.Issue {
	maxOcc := rcIntParam(fc, "LiteralChecker.maxOccurancesOfLocal", 3)
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]

		body := sp.BodyText(src)
		if body == "" {
			continue
		}

		counts := map[string]int{}
		if sp.Params >= 0 {
			out = append(out, scanLiteralsText(fc, body, sp.Body, maxOcc, counts, sp.Name, localLiteralMessage, nil)...)
		} else {
			for _, r := range regionsAt(body, sp.Body) {
				if r.Kind == parser.RegionScript {
					out = append(out, scanLiteralsText(fc, r.Text, r.Offset, maxOcc, counts, sp.Name, localLiteralMessage, nil)...)
				}
			}

			for _, tag := range parser.CFTags(body, "cfset", "cfif", "cfelseif", "cfreturn") {
				if tag.Close {
					continue
				}

				txt := tag.Text()
				if len(txt) <= len(tag.Name)+2 {
					continue
				}

				innerStart := len(tag.Name) + 1
				out = append(out, scanLiteralsText(fc, txt[innerStart:len(txt)-1], sp.Body+tag.Start+innerStart, maxOcc, counts, sp.Name, localLiteralMessage, nil)...)
			}
		}
	}

	return out
}

func checkGlobalLiteralUsedTooOften(fc *FileContext) []report.Issue {
	maxOcc := rcIntParam(fc, "LiteralChecker.maxOccurancesOfGlobal", 3)
	counts := map[string]int{}

	// A literal inside a function is the local rule's, counted per function:
	// counted here too, every repeat in a function was reported twice.
	inFunction := fc.functionBodies().inBody

	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			out = append(out, scanLiteralsText(fc, r.Text, r.Offset, maxOcc, counts, "", globalLiteralMessage, inFunction)...)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close {
			continue
		}

		txt := tag.Text()
		if len(txt) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		out = append(out, scanLiteralsText(fc, txt[innerStart:len(txt)-1], tag.Start+innerStart, maxOcc, counts, "", globalLiteralMessage, inFunction)...)
	}

	return out
}

// Messages of the two literal rules, as CFLint words them: a literal inside a
// function is counted per function and reported as local, one outside every
// function is counted per file and reported as global.
const (
	localLiteralMessage  = "Literal %s occurs several times in the same file. Consider giving it a name and not hard coding values."
	globalLiteralMessage = "Literal %s occurs several times in one or more files. Consider giving it a name and not hard coding values."
)

// scanLiteralsText counts the literals in text and reports each one past
// maxOcc with msgFormat. A token at an offset skip accepts is not counted: the
// global rule skips the literals of functions, which are the local rule's.
func scanLiteralsText(fc *FileContext, text string, baseOffset, maxOcc int, counts map[string]int, funcName, msgFormat string, skip func(offset int) bool) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var out []report.Issue

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			break
		}

		if tok.Kind != parser.TokString && tok.Kind != parser.TokNumber {
			continue
		}

		if skip != nil && skip(baseOffset+tok.Offset) {
			continue
		}

		val := tok.Value
		if tok.Kind == parser.TokString {
			val = unquoteCFMLString(val)
		}

		low := strings.ToLower(strings.TrimSpace(val))
		if defaultIgnoredLiterals[low] {
			continue
		}

		counts[val]++
		if counts[val] > maxOcc {
			msg := fmt.Sprintf(msgFormat, val)
			if funcName != "" {
				out = append(out, issueInFunc(fc, baseOffset+tok.Offset, msg, val, funcName))
			} else {
				out = append(out, fc.IssueAt(baseOffset+tok.Offset, msg, val))
			}
		}
	}

	return out
}

func checkUnquotedStructKey(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			out = append(out, scanUnquotedStructKeys(fc, r.Text, r.Offset)...)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfreturn") {
		if tag.Close {
			continue
		}

		txt := tag.Text()
		if len(txt) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		out = append(out, scanUnquotedStructKeys(fc, txt[innerStart:len(txt)-1], tag.Start+innerStart)...)
	}

	return out
}

func scanUnquotedStructKeys(fc *FileContext, text string, baseOffset int) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var toks []parser.Token

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			break
		}

		toks = append(toks, tok)
	}

	// Track whether each `{` brace level is a struct literal (true) or a code block (false).
	var braceStack []bool

	var out []report.Issue

	for i := range toks {
		tok := toks[i]

		switch tok.Kind {
		case parser.TokLBrace:
			isStruct := i > 0 && isStructLiteralPredecessor(toks[i-1])
			braceStack = append(braceStack, isStruct)
		case parser.TokRBrace:
			if len(braceStack) > 0 {
				braceStack = braceStack[:len(braceStack)-1]
			}
		case parser.TokIdent:
			if len(braceStack) > 0 && braceStack[len(braceStack)-1] &&
				i+1 < len(toks) && (toks[i+1].Kind == parser.TokEquals || toks[i+1].Kind == parser.TokColon) &&
				(i == 0 || toks[i-1].Kind == parser.TokLBrace || toks[i-1].Kind == parser.TokComma) {
				out = append(out, fc.IssueAt(baseOffset+tok.Offset, fmt.Sprintf("Unquoted struct key %s is not case-sensitive. Quoting it is recommended.", tok.Value), tok.Value))
			}
		default:
		}
	}

	return out
}

func isStructLiteralPredecessor(prev parser.Token) bool {
	switch prev.Kind {
	case parser.TokEquals, parser.TokColon, parser.TokLParen, parser.TokComma, parser.TokLBracket:
		return true
	case parser.TokIdent:
		return strings.EqualFold(prev.Value, "return")
	case parser.TokOther:
		return prev.Value == "?"
	default:
		return false
	}
}

func checkStructArrayNotation(fc *FileContext) []report.Issue {
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]

		body := sp.BodyText(src)
		if body == "" {
			continue
		}

		if sp.Params >= 0 {
			out = append(out, scanStructDotAssign(fc, body, sp.Body, sp.Name, nil)...)
		} else {
			for _, r := range regionsAt(body, sp.Body) {
				if r.Kind == parser.RegionScript {
					out = append(out, scanStructDotAssign(fc, r.Text, r.Offset, sp.Name, nil)...)
				}
			}

			for _, tag := range parser.CFTags(body, "cfset") {
				if tag.Close {
					continue
				}

				txt := tag.Text()
				if len(txt) <= len(tag.Name)+2 {
					continue
				}

				innerStart := len(tag.Name) + 1
				out = append(out, scanStructDotAssign(fc, txt[innerStart:len(txt)-1], sp.Body+tag.Start+innerStart, sp.Name, nil)...)
			}
		}
	}

	return append(out, structDotAssignsOutsideFunctions(fc)...)
}

// structDotAssignsOutsideFunctions is checkStructArrayNotation for a template's
// own code and a component's body.
func structDotAssignsOutsideFunctions(fc *FileContext) []report.Issue {
	var out []report.Issue

	inBody := fc.functionBodies().inBody

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			out = append(out, scanStructDotAssign(fc, r.Text, r.Offset, "", inBody)...)
		}
	}

	for _, tag := range fc.Tags("cfset") {
		inner := len(tag.Name) + 1

		if txt := tag.Text(); !tag.Close && len(txt) > inner+1 && !inBody(tag.Start) {
			out = append(out, scanStructDotAssign(fc, txt[inner:len(txt)-1], tag.Start+inner, "", nil)...)
		}
	}

	return out
}

// scanStructDotAssign reports the `s.key = ...` writes in text. skip, when not
// nil, is asked whether to pass over an offset in the file.
func scanStructDotAssign(fc *FileContext, text string, baseOffset int, funcName string, skip func(int) bool) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var toks []parser.Token

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			break
		}

		toks = append(toks, tok)
	}

	var out []report.Issue

	for i := 2; i < len(toks); i++ {
		if toks[i].Kind != parser.TokIdent || toks[i-1].Kind != parser.TokDot {
			continue
		}

		if !isDirectAssignLHS(toks, i) || skip != nil && skip(baseOffset+toks[i].Offset) {
			continue
		}

		// Skip direct scope assignments like `variables.x = 1`, `local.x = 1`, `this.x = 1`.
		if toks[i-2].Kind == parser.TokIdent && cfmlScopes[strings.ToLower(toks[i-2].Value)] &&
			(i < 3 || toks[i-3].Kind != parser.TokDot) {
			continue
		}

		out = append(out, issueInFunc(fc, baseOffset+toks[i].Offset, fmt.Sprintf("Unquoted struct key %s is not case-sensitive. Use array notation instead.", toks[i].Value), toks[i].Value, funcName))
	}

	return out
}
