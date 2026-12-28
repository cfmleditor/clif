package lint

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerHintAndTypeRules(DefaultRegistry)
}

func registerHintAndTypeRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "FUNCTION_TYPE_MISSING",
		DefaultSeverity: "WARNING",
		Check:           checkFunctionTypeMissing,
	})
	reg.Register(Rule{
		Code:            "FUNCTION_TYPE_ANY",
		DefaultSeverity: "WARNING",
		Check:           checkFunctionTypeAny,
	})
	reg.Register(Rule{
		Code:            "COMPONENT_HINT_MISSING",
		DefaultSeverity: "INFO",
		Check:           checkComponentHintMissing,
	})
	reg.Register(Rule{
		Code:            "FUNCTION_HINT_MISSING",
		DefaultSeverity: "INFO",
		Check:           checkFunctionHintMissing,
	})
	reg.Register(Rule{
		Code:            "ARG_HINT_MISSING",
		DefaultSeverity: "INFO",
		Check:           checkArgHintMissing,
	})
	reg.Register(Rule{
		Code:            "ARG_HINT_MISSING_SCRIPT",
		DefaultSeverity: "INFO",
		Check:           checkArgHintMissingScript,
	})
	reg.Register(Rule{
		Code:            "ARGUMENT_MISSING_NAME",
		DefaultSeverity: "INFO",
		Check:           checkArgMissingName,
	})
	reg.Register(Rule{
		Code:            "ARG_DEFAULT_MISSING",
		DefaultSeverity: "WARNING",
		Check:           checkArgDefaultMissing,
	})
	reg.Register(Rule{
		Code:            "ARG_TYPE_ANY",
		DefaultSeverity: "WARNING",
		Check:           checkArgTypeAny,
	})
	reg.Register(Rule{
		Code:            "USE_DISPLAY_NAME",
		DefaultSeverity: "INFO",
		Check:           checkUseDisplayName,
	})
}

var funcAccessModifiers = map[string]bool{
	"public":   true,
	"private":  true,
	"package":  true,
	"remote":   true,
	"static":   true,
	"final":    true,
	"abstract": true,
	"default":  true,
}

// extractFuncReturnType returns the declared return type of a FunctionSpan,
// or "" if omitted.
func extractFuncReturnType(src string, sp *parser.FunctionSpan) string {
	// The header runs to the body, or, for a declaration with none (an
	// interface method), to its parameters or its end: read only to the body,
	// every typed interface method had no return type.
	end := sp.Body
	if end <= sp.Start {
		end = sp.Params
	}

	if end <= sp.Start {
		end = sp.End
	}

	if sp.Start < 0 || end <= sp.Start || end > len(src) {
		return ""
	}

	header := src[sp.Start:end]

	// Tag function: `<cffunction ...>`
	if sp.Params < 0 {
		for _, tag := range parser.CFTags(header, "cffunction") {
			if !tag.Close {
				if rt, ok := tag.Attr("returntype"); ok {
					return strings.TrimSpace(rt)
				}

				return ""
			}
		}

		return ""
	}

	// Script function: scan tokens before `function` keyword.
	sc := parser.NewSourceScanner(header)

	var retType strings.Builder

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			break
		}

		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "function") {
			break
		}

		if tok.Kind == parser.TokIdent && funcAccessModifiers[strings.ToLower(tok.Value)] && retType.Len() == 0 {
			continue
		}

		if tok.Kind == parser.TokIdent || tok.Kind == parser.TokDot {
			retType.WriteString(tok.Value)
		}
	}

	return retType.String()
}

func checkFunctionTypeMissing(fc *FileContext) []report.Issue {
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]
		if sp.Name == "" {
			continue
		}

		if extractFuncReturnType(src, sp) == "" {
			out = append(out, issueInFunc(fc, sp.Start, fmt.Sprintf("Function %s is missing a return type.", sp.Name), sp.Name, sp.Name))
		}
	}

	return out
}

func checkFunctionTypeAny(fc *FileContext) []report.Issue {
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]
		if sp.Name == "" {
			continue
		}

		if strings.EqualFold(extractFuncReturnType(src, sp), "any") {
			out = append(out, issueInFunc(fc, sp.Start, fmt.Sprintf("Function %s return type is any. Please change to be the correct type.", sp.Name), sp.Name, sp.Name))
		}
	}

	return out
}

// hasPrecedingDocComment reports whether a non-empty block comment (`/* ... */`
// or `<!--- ... --->`) immediately precedes offset (ignoring whitespace).
func hasPrecedingDocComment(src string, offset int) bool {
	return hasNonEmptyDocText(precedingDocComment(src, offset))
}

// precedingDocComment is what the block comment before offset says, or "". A comment that only
// suppresses a rule describes nothing: it is stepped over, so it neither
// stands in for a hint nor hides the one above it.
func precedingDocComment(src string, offset int) string {
	if offset <= 0 || offset > len(src) {
		return ""
	}

	before := src[:offset]

	for {
		before = strings.TrimRight(before, " \t\r\n")

		start, body := lastComment(before)

		// A line comment is a note, not a hint.
		if start < 0 || !onlySuppresses(body) && strings.HasPrefix(before[start:], "//") {
			return ""
		}

		if !onlySuppresses(body) {
			return body
		}

		before = before[:start]
	}
}

// lastComment is where the comment text ends with starts, and what it says, or
// -1. A line comment counts only on a line of its own.
func lastComment(text string) (start int, body string) {
	if inner, ok := strings.CutSuffix(text, "*/"); ok {
		if at := strings.LastIndex(inner, "/*"); at >= 0 {
			return at, inner[at+len("/*"):]
		}

		return -1, ""
	}

	if inner, ok := strings.CutSuffix(text, "--->"); ok {
		// CFML comments nest: the one that closes here opens before those in it.
		opens, closes := strings.LastIndex(inner, "<!---"), strings.LastIndex(inner, "--->")
		for depth := 1; opens >= 0; {
			if closes > opens {
				depth++
				closes = strings.LastIndex(inner[:closes], "--->")

				continue
			}

			depth--
			if depth == 0 {
				return opens, inner[opens+len("<!---"):]
			}

			opens = strings.LastIndex(inner[:opens], "<!---")
		}

		return -1, ""
	}

	line := strings.LastIndexByte(text, '\n') + 1
	indent := len(text[line:]) - len(strings.TrimLeft(text[line:], " \t"))

	if note, ok := strings.CutPrefix(text[line+indent:], "//"); ok {
		return line + indent, note
	}

	return -1, ""
}

// onlySuppresses reports whether every line of a comment that says anything is
// an @CFLintIgnore.
func onlySuppresses(body string) bool {
	found := false

	for line := range strings.SplitSeq(body, "\n") {
		t := docText(line)
		if t == "" {
			continue
		}

		if !strings.HasPrefix(t, "@CFLintIgnore") {
			return false
		}

		found = true
	}

	return found
}

func hasNonEmptyDocText(body string) bool {
	for line := range strings.SplitSeq(body, "\n") {
		if docText(line) != "" {
			return true
		}
	}

	return false
}

// docText is what one line of a block comment says, without its leading stars.
func docText(line string) string {
	return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "*"))
}

// hasHintAttrInHeader checks whether a script component/function header contains
// a non-empty `hint="..."` or `hint='...'` attribute.
func hasHintAttrInHeader(header string) bool {
	if parser.IndexFold(header, "hint") < 0 {
		return false
	}

	sc := parser.NewSourceScanner(header)
	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return false
		}

		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "hint") {
			eq := sc.NextSkipComments()
			if eq.Kind == parser.TokEquals {
				val := sc.NextSkipComments()
				if val.Kind == parser.TokString && strings.TrimSpace(unquoteCFMLString(val.Value)) != "" {
					return true
				}
			}
		}
	}
}

func checkComponentHintMissing(fc *FileContext) []report.Issue {
	if !strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return nil
	}

	src := fc.Text()
	compName := strings.TrimSuffix(filepath.Base(fc.Path), filepath.Ext(fc.Path))

	// Tag component: `<cfcomponent ...>`
	for _, tag := range fc.Tags("cfcomponent") {
		if tag.Close {
			continue
		}

		if h, ok := tag.Attr("hint"); ok && strings.TrimSpace(h) != "" {
			return nil
		}

		if hasPrecedingDocComment(src, tag.Start) {
			return nil
		}

		return []report.Issue{fc.IssueAt(tag.Start, fmt.Sprintf("Component %s is missing a hint.", compName), compName)}
	}

	// Script component: `component ... {`
	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		sc := parser.NewSourceScanner(r.Text)
		for {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF {
				break
			}

			if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "component") {
				absOff := r.Offset + tok.Offset
				braceRel := strings.IndexByte(r.Text[tok.Offset:], '{')

				header := r.Text[tok.Offset:]
				if braceRel >= 0 {
					header = r.Text[tok.Offset : tok.Offset+braceRel]
				}

				if hasHintAttrInHeader(header) || hasPrecedingDocComment(src, absOff) {
					return nil
				}

				return []report.Issue{fc.IssueAt(absOff, fmt.Sprintf("Component %s is missing a hint.", compName), compName)}
			}
		}
	}

	return nil
}

func checkFunctionHintMissing(fc *FileContext) []report.Issue {
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]
		if sp.Name == "" || sp.Start < 0 {
			continue
		}

		// An interface's or an abstract function has no body: its header is
		// the whole declaration.
		end := sp.Body
		if end < 0 {
			end = sp.End
		}

		if end <= sp.Start || end > len(src) {
			continue
		}

		header := src[sp.Start:end]
		hasHint := false

		if sp.Params < 0 {
			for _, tag := range parser.CFTags(header, "cffunction") {
				if !tag.Close {
					if h, ok := tag.Attr("hint"); ok && strings.TrimSpace(h) != "" {
						hasHint = true
					}

					break
				}
			}
		} else {
			hasHint = hasHintAttrInHeader(header)
		}

		if !hasHint && !hasPrecedingDocComment(src, sp.Start) {
			out = append(out, issueInFunc(fc, sp.Start, fmt.Sprintf("Function %s is missing a hint.", sp.Name), sp.Name, sp.Name))
		}
	}

	return out
}

func checkArgHintMissing(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, tag := range fc.Tags("cfargument") {
		if tag.Close {
			continue
		}

		name, ok := tag.Attr("name")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}

		if h, has := tag.Attr("hint"); has && strings.TrimSpace(h) != "" {
			continue
		}

		out = append(out, fc.IssueAt(tag.Start, fmt.Sprintf("Argument %s is missing a hint.", name), name))
	}

	return out
}

func checkArgMissingName(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, tag := range fc.Tags("cfargument") {
		if tag.Close {
			continue
		}

		if name, ok := tag.Attr("name"); !ok || strings.TrimSpace(name) == "" {
			out = append(out, fc.IssueAt(tag.Start, "Argument is missing a name.", ""))
		}
	}

	return out
}

func checkArgHintMissingScript(fc *FileContext) []report.Issue {
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]
		if sp.Params < 0 {
			continue
		}

		pText := sp.ParamsText(src)
		if pText == "" {
			continue
		}

		doc := precedingDocComment(src, sp.Start)
		a := &unusedFuncAnalysis{localSeen: map[string]bool{}, used: map[string]bool{}, paramNames: map[string]bool{}}
		collectUnusedScriptParams(pText, sp.Params+1, a)

		for _, p := range a.params {
			if hasDocArgTag(doc, p.name) {
				continue
			}

			out = append(out, issueInFunc(fc, p.offset, fmt.Sprintf("Argument %s is missing a hint. Use javadoc style annotations.", p.name), p.name, sp.Name))
		}
	}

	return out
}

func hasDocArgTag(doc, argName string) bool {
	if doc == "" {
		return false
	}

	tag := "@" + strings.ToLower(argName)

	for line := range strings.SplitSeq(doc, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "*"))
		low := strings.ToLower(t)

		if strings.HasPrefix(low, tag) {
			// "@index" describes index, not an argument called id.
			rest := t[len(tag):]
			if rest != "" && !lex.IsIdent(rest[0]) && strings.TrimSpace(rest) != "" {
				return true
			}
		}
	}

	return false
}

func checkArgDefaultMissing(fc *FileContext) []report.Issue {
	src := fc.Text()

	var out []report.Issue

	// 1. Tag `<cfargument>` without `required="true"` and without `default`.
	for _, tag := range fc.Tags("cfargument") {
		if tag.Close {
			continue
		}

		name, ok := tag.Attr("name")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}

		if req, hasReq := tag.Attr("required"); hasReq && (strings.EqualFold(req, "true") || strings.EqualFold(req, "yes") || req == "1") {
			continue
		}

		if _, hasDef := tag.Attr("default"); hasDef {
			continue
		}

		out = append(out, fc.IssueAt(tag.Start, fmt.Sprintf("Argument %s is not required and does not define a default value.", name), name))
	}

	// 2. Script function parameters without `required` and without `=`.
	spans := fc.ParseResult().FunctionSpans()
	for i := range spans {
		sp := &spans[i]

		pText := sp.ParamsText(src)
		if pText == "" || sp.Params < 0 {
			continue
		}

		out = append(out, checkScriptArgDefaults(fc, pText, sp.Params+1, sp.Name)...)
	}

	return out
}

func checkScriptArgDefaults(fc *FileContext, paramsText string, baseOffset int, funcName string) []report.Issue {
	sc := parser.NewSourceScanner(paramsText)

	var (
		out   []report.Issue
		toks  []parser.Token
		depth = 0
	)

	flush := func() {
		if len(toks) == 0 {
			return
		}

		required := false
		hasDefault := false

		var nameTok parser.Token

		for _, t := range toks {
			if t.Kind == parser.TokEquals {
				hasDefault = true

				break
			}

			if t.Kind == parser.TokIdent && strings.EqualFold(t.Value, "required") {
				required = true

				continue
			}

			if t.Kind == parser.TokIdent {
				nameTok = t
			}
		}

		if !required && !hasDefault && nameTok.Kind == parser.TokIdent {
			out = append(out, issueInFunc(fc, baseOffset+nameTok.Offset, fmt.Sprintf("Argument %s is not required and does not define a default value.", nameTok.Value), nameTok.Value, funcName))
		}

		toks = toks[:0]
	}

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			flush()

			break
		}

		switch tok.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if depth > 0 {
				depth--
			}
		case parser.TokComma:
			if depth == 0 {
				flush()

				continue
			}
		default:
		}

		toks = append(toks, tok)
	}

	return out
}

func checkArgTypeAny(fc *FileContext) []report.Issue {
	src := fc.Text()

	var out []report.Issue

	// 1. Tag `<cfargument type="any">`.
	for _, tag := range fc.Tags("cfargument") {
		if tag.Close {
			continue
		}

		name, ok := tag.Attr("name")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}

		if typ, has := tag.Attr("type"); has && strings.EqualFold(strings.TrimSpace(typ), "any") {
			out = append(out, fc.IssueAt(tag.Start, fmt.Sprintf("Argument %s type is any. Please change to be the correct type.", name), name))
		}
	}

	// 2. Script `[required] any paramName`.
	spans := fc.ParseResult().FunctionSpans()
	for i := range spans {
		sp := &spans[i]

		pText := sp.ParamsText(src)
		if pText == "" || sp.Params < 0 {
			continue
		}

		out = append(out, checkScriptArgTypeAny(fc, pText, sp.Params+1, sp.Name)...)
	}

	return out
}

func checkScriptArgTypeAny(fc *FileContext, paramsText string, baseOffset int, funcName string) []report.Issue {
	sc := parser.NewSourceScanner(paramsText)

	var (
		out   []report.Issue
		toks  []parser.Token
		depth = 0
	)

	flush := func() {
		if len(toks) == 0 {
			return
		}

		var head []parser.Token

		for _, t := range toks {
			if t.Kind == parser.TokEquals {
				break
			}

			if t.Kind == parser.TokIdent && !strings.EqualFold(t.Value, "required") {
				head = append(head, t)
			}
		}

		if len(head) >= 2 && strings.EqualFold(head[0].Value, "any") {
			nameTok := head[len(head)-1]
			out = append(out, issueInFunc(fc, baseOffset+nameTok.Offset, fmt.Sprintf("Argument %s type is any. Please change to be the correct type.", nameTok.Value), nameTok.Value, funcName))
		}

		toks = toks[:0]
	}

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			flush()

			break
		}

		switch tok.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if depth > 0 {
				depth--
			}
		case parser.TokComma:
			if depth == 0 {
				flush()

				continue
			}
		default:
		}

		toks = append(toks, tok)
	}

	return out
}

func checkUseDisplayName(fc *FileContext) []report.Issue {
	for _, tag := range fc.Tags("cfcomponent") {
		if tag.Close {
			continue
		}

		if name, ok := tag.Attr("name"); ok && strings.TrimSpace(name) != "" {
			return []report.Issue{fc.IssueAt(tag.Start, fmt.Sprintf("Use displayName attribute instead of name attribute on component %s.", name), name)}
		}

		return nil
	}

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		sc := parser.NewSourceScanner(r.Text)
		for {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF {
				break
			}

			if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "component") {
				absOff := r.Offset + tok.Offset
				braceRel := strings.IndexByte(r.Text[tok.Offset:], '{')

				header := r.Text[tok.Offset:]
				if braceRel >= 0 {
					header = r.Text[tok.Offset : tok.Offset+braceRel]
				}

				if name := extractNamedAttr(header, "name"); name != "" {
					return []report.Issue{fc.IssueAt(absOff, fmt.Sprintf("Use displayName attribute instead of name attribute on component %s.", name), name)}
				}

				return nil
			}
		}
	}

	return nil
}

func extractNamedAttr(header, attr string) string {
	sc := parser.NewSourceScanner(header)
	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return ""
		}

		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, attr) {
			eq := sc.NextSkipComments()
			if eq.Kind == parser.TokEquals {
				val := sc.NextSkipComments()
				if val.Kind == parser.TokString {
					return strings.TrimSpace(unquoteCFMLString(val.Value))
				}
			}
		}
	}
}
