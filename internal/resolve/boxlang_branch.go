package resolve

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
)

// BoxLang 9f780ee (runtime/bifs/global). A portable CFML file can call
// these in an engine-specific branch. Do not add them to CFML globals.
func (r *Resolver) boxLangBranch(pr *parser.ParseResult, c *parser.CallSite) bool {
	switch strings.ToLower(c.FuncName) {
	case "getclassmetadata", "objectserialize", "objectdeserialize", "isrange", "isboxset", "ormgethibernateversion", "getmodulelist":
	default:
		return false
	}

	if pr == nil || !c.HasSpan || int(c.StartByte) > len(pr.Content) {
		return false
	}

	tokens := r.fileTokens(pr)

	i := sort.Search(len(tokens), func(i int) bool { return tokens[i].Offset >= int(c.StartByte) })
	if i == len(tokens) || tokens[i].Offset != int(c.StartByte) {
		return false
	}

	var b strings.Builder
	for _, tok := range tokens[max(0, i-18):i] {
		wheelsWriteToken(&b, tok)
	}

	before := b.String()

	switch strings.ToLower(c.FuncName) {
	case "getclassmetadata":
		return strings.HasSuffix(before, wheelsTokens(`=server.keyExists("boxlang")?`)) || strings.HasSuffix(before, wheelsTokens(`return server.keyExists("boxlang")?`))
	case "objectserialize", "objectdeserialize", "ormgethibernateversion":
		return strings.HasSuffix(before, wheelsTokens(`if(server.keyExists("boxlang")){return`)) || strings.HasSuffix(before, wheelsTokens(`if(server.keyExists("boxlang")){return toBase64(`))
	case "isrange", "isboxset":
		if !strings.HasSuffix(before, wheelsTokens("if(variables.IS_BOXLANG &&")) {
			return false
		}

		writes := writesTo(pr.Assignments(), "IS_BOXLANG", writeRule{compound: true, scopes: []string{"variables"}})

		return len(writes) == 1 && writes[0].At < int(c.StartByte) && strings.EqualFold(writes[0].Target, "variables.IS_BOXLANG") && wheelsTokens(writes[0].ValueText(pr.Content)) == wheelsTokens(`server.keyExists("boxlang")`)
	case "getmodulelist":
		return boxLangExitGuard(pr, c)
	}

	return false
}

// boxLangReturn returns the native type of a BoxLang BIF chained on an
// engine-guarded branch (e.g. getModuleList().keyArray().findNoCase("bxai")).
func (r *Resolver) boxLangReturn(pr *parser.ParseResult, c *parser.CallSite, first string) string {
	if strings.EqualFold(first, "getmodulelist") && boxLangExitGuard(pr, c) {
		return nativetype.Type("struct")
	}

	return ""
}

// boxLangExitGuard reports whether the enclosing function guards the call
// with an early `if ( !server.keyExists( "boxlang" ) ) { throw( ... ); }`.
func boxLangExitGuard(pr *parser.ParseResult, c *parser.CallSite) bool {
	if pr == nil || !c.HasSpan || int(c.StartByte) > len(pr.Content) {
		return false
	}

	scope := pr.FuncScopeAt(int(c.Line))

	start, ok := lineOffset(pr.Content, scope.Start)
	if !ok || start >= int(c.StartByte) {
		return false
	}

	body := wheelsTokens(pr.Content[start:c.StartByte])

	return strings.Contains(body, wheelsTokens(`if(!server.keyExists("boxlang")){throw(`))
}

// The assertion helpers fail by throwing. Recognise only their Range and
// BoxSet member contracts, never an unrelated actual/expected receiver.
func (r *Resolver) boxLangAssertion(pr *parser.ParseResult, c *parser.CallSite) bool {
	if len(c.Chain) != 0 || (!strings.EqualFold(c.Variable, "arguments.actual") && !strings.EqualFold(c.Variable, "arguments.expected")) || pr == nil || !pr.URI.IsFile() || !c.HasSpan || int(c.StartByte) > len(pr.Content) {
		return false
	}

	file := fileuri.Path(pr.URI)
	if !strings.HasSuffix(strings.ToLower(filepath.ToSlash(file)), "/testbox/system/assertion.cfc") {
		return false
	}

	methods := r.sourceMethods(file)
	if !strings.Contains(methods["fail"].body, wheelsTokens(`throw(type="TestBox.AssertionFailed",`)) {
		return false
	}

	scope := pr.FuncScopeAt(int(c.Line))

	start, ok := lineOffset(pr.Content, scope.Start)
	if !ok || start >= int(c.StartByte) {
		return false
	}

	body := withoutOptionalSemicolons(wheelsTokens(pr.Content[start:c.StartByte]))

	name := strings.TrimPrefix(strings.ToLower(c.Variable), "arguments.")
	if len(writesTo(onLines(pr.Assignments(), scope.Start, int(c.Line)), name, writeRule{compound: true, scopes: []string{"arguments"}})) != 0 {
		return false
	}

	switch strings.ToLower(c.FuncName) {
	case "union", "intersection", "difference", "symmetricdifference":
		return strings.Contains(methods["isthisaset"].body, wheelsTokens(`return isInstanceOf(arguments.target,"BoxSet")`)) && strings.Contains(withoutOptionalSemicolons(methods["isaset"].body), wheelsTokens("if(!isThisASet(arguments.actual)){fail(arguments.message)}")) && strings.Contains(body, wheelsTokens("isASet("+c.Variable+",arguments.message)"))
	case "hasto", "getto", "clamp":
		return strings.Contains(body, wheelsTokens(`if(!isInstanceOf(arguments.actual,"Range")||!isInstanceOf(arguments.expected,"Range")){fail(arguments.message)}`)) || strings.Contains(body, wheelsTokens(`if(!isInstanceOf(`+c.Variable+`,"Range")){fail(arguments.message)}`))
	}

	return false
}

// withoutOptionalSemicolons is tokens, as wheelsTokens writes them, without the
// `;` CFScript allows but does not need before a `}`. TestBox leaves it out and
// a formatter writes it.
func withoutOptionalSemicolons(tokens string) string {
	return strings.ReplaceAll(tokens, "\t;\t}", "\t}")
}
