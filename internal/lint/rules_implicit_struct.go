package lint

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	DefaultRegistry.Register(Rule{
		Code:            "IMPLICIT_STRUCT_CREATION",
		DefaultSeverity: "WARNING",
		Check:           checkImplicitStructCreation,
	})
}

// checkImplicitStructCreation flags dotted or indexed property assignments
// (`args.foo = 1`, `args["foo"] = 1`, `local.args.foo = 1`, `variables.args.foo = 1`)
// on a variable that was never explicitly initialized first (`args = {}`,
// `var args = {}`, parameter, component property, or tag output binding).
func checkImplicitStructCreation(fc *FileContext) []report.Issue {
	src := fc.Text()
	isCFM := strings.EqualFold(filepath.Ext(fc.Path), ".cfm")

	if isCFM {
		return checkImplicitStructInCFM(fc, src)
	}

	// For .cfc files, pre-seed component properties and file-scope declarations,
	// and what ancestors and included templates initialize.
	compInit := collectComponentInitVars(fc)
	maps.Copy(compInit, workspaceInitVars(fc))
	spans := fc.ParseResult().FunctionSpans()

	var out []report.Issue

	for i := range spans {
		sp := &spans[i]

		body := sp.BodyText(src)
		if body == "" {
			continue
		}

		initialized := make(map[string]bool, len(compInit)+8)
		for k := range compInit {
			initialized[k] = true
		}

		code := codeOf(sp, body, 0)

		// Parameters & <cfargument>/<cfcatch> are initialized.
		if sp.Params >= 0 {
			if pText := sp.ParamsText(src); pText != "" {
				collectScriptParamNames(pText, initialized)
			}
		} else {
			collectNamedTags(code.tags, "cfargument", initialized)
		}

		collectNamedTags(code.tags, "cfcatch", initialized)
		collectTagInitVars(code.tags, initialized)

		reported := map[string]bool{}

		// The script and the <cfset> tags, in the order they are written, so a
		// `<cfset var x = ArrayNew(1)>` initializes x for a script block after
		// it. Scanning every script block before any cfset reported `x[i] =
		// ...` in the block as an implicit struct.
		for _, pc := range codePieces(code) {
			out = append(out, scanImplicitStructScript(fc, pc.text, sp.Body+pc.at, sp.Name, initialized, reported)...)
		}
	}

	return out
}

// codePiece is a stretch of script inside a function's body: a script region,
// or the inside of a <cfset>; at is its offset in the body.
type codePiece struct {
	text string
	at   int
}

// codePieces returns the script and the <cfset> contents of a function's body,
// in source order.
func codePieces(code bodyCode) []codePiece {
	var pieces []codePiece

	for _, r := range code.regions {
		if r.Kind == parser.RegionScript {
			pieces = append(pieces, codePiece{r.Text, r.Offset})
		}
	}

	for _, tag := range parser.CFTags(code.tags, "cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close || !strings.EqualFold(tag.Name, "cfset") {
			continue
		}

		txt := tag.Text()
		if len(txt) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		pieces = append(pieces, codePiece{txt[innerStart : len(txt)-1], tag.Start + innerStart})
	}

	slices.SortStableFunc(pieces, func(a, b codePiece) int { return cmp.Compare(a.at, b.at) })

	return pieces
}

func checkImplicitStructInCFM(fc *FileContext, src string) []report.Issue {
	initialized := map[string]bool{}
	collectTagInitVars(src, initialized)
	maps.Copy(initialized, workspaceInitVars(fc))

	reported := map[string]bool{}

	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			out = append(out, scanImplicitStructScript(fc, r.Text, r.Offset, "", initialized, reported)...)

			continue
		}

		for _, tag := range parser.CFTags(r.Text, "cfset", "cfif", "cfelseif", "cfreturn") {
			if tag.Close || !strings.EqualFold(tag.Name, "cfset") {
				continue
			}

			txt := tag.Text()
			if len(txt) <= len(tag.Name)+2 {
				continue
			}

			innerStart := len(tag.Name) + 1
			out = append(out, scanImplicitStructScript(fc, txt[innerStart:len(txt)-1], r.Offset+tag.Start+innerStart, "", initialized, reported)...)
		}
	}

	return out
}

// collectComponentInitVars returns the component-scope names a component
// initializes anywhere: in its pseudo-constructor, as a <cfproperty>, by a
// `variables.x = ...` or `this.x = ...` in any of its methods, or, for a
// method that copies its arguments into the variables scope
// (`variables[key] = arguments[key]` in a loop, or
// `structAppend(variables, arguments)`), each of that method's arguments.
//
// Methods count whatever order they run in: init() setting
// `variables.cache = {}` initializes cache for every other method, as CFLint
// judges it. Only the pseudo-constructor counted, so each such method was
// reported (85 findings on one project).
func collectComponentInitVars(fc *FileContext) map[string]bool {
	vars := map[string]bool{}
	src := fc.Text()

	for _, v := range fc.ParseResult().AllVars() {
		if v.FuncStart < 0 && (v.Scope == parser.ScopeVariables || v.Scope == parser.ScopeThis) {
			vars[strings.ToLower(v.Name)] = true
		}
	}

	for _, tag := range fc.Tags("cfproperty") {
		if !tag.Close {
			if name, ok := tag.Attr("name"); ok && strings.TrimSpace(name) != "" {
				vars[strings.ToLower(strings.TrimSpace(name))] = true
			}
		}
	}

	spans := fc.ParseResult().FunctionSpans()
	for i := range spans {
		sp := &spans[i]

		body := sp.BodyText(src)
		if body == "" {
			continue
		}

		pieces := codePieces(codeOf(sp, body, 0))
		copiesArgs := false

		for _, pc := range pieces {
			if collectScopeAssigns(&fc.tokens, pc.text, vars) {
				copiesArgs = true
			}
		}

		if !copiesArgs {
			continue
		}

		if sp.Params >= 0 {
			if pText := sp.ParamsText(src); pText != "" {
				collectScriptParamNames(pText, vars)
			}
		} else {
			collectNamedTags(body, "cfargument", vars)
		}
	}

	return vars
}

// collectScopeAssigns records in dst each name text assigns directly in the
// variables or this scope (`variables.x = ...`, not `variables.x.y = ...`),
// and reports whether text copies the arguments scope into the variables
// scope: `variables[k] = arguments[k]` or `structAppend(variables, arguments)`.
func collectScopeAssigns(tokens *tokenCache, text string, dst map[string]bool) (copiesArgs bool) {
	toks := tokens.of(text)

	is := func(i int, kind parser.TokenKind, word string) bool {
		return i < len(toks) && toks[i].Kind == kind && (word == "" || strings.EqualFold(toks[i].Value, word))
	}

	for i := range toks {
		if i > 0 && toks[i-1].Kind == parser.TokDot {
			continue
		}

		if toks[i].Kind != parser.TokIdent {
			continue
		}

		low := strings.ToLower(toks[i].Value)

		switch {
		case (low == "variables" || low == "this") && is(i+1, parser.TokDot, "") && is(i+2, parser.TokIdent, "") && isDirectAssignLHS(toks, i+2):
			dst[strings.ToLower(toks[i+2].Value)] = true
		case low == "variables" && is(i+1, parser.TokLBracket, "") && is(i+2, parser.TokIdent, "") && is(i+3, parser.TokRBracket, "") &&
			is(i+4, parser.TokEquals, "") && is(i+5, parser.TokIdent, "arguments") && is(i+6, parser.TokLBracket, "") &&
			is(i+7, parser.TokIdent, toks[i+2].Value) && is(i+8, parser.TokRBracket, ""):
			copiesArgs = true
		case low == "structappend" && is(i+1, parser.TokLParen, "") && is(i+2, parser.TokIdent, "variables") &&
			is(i+3, parser.TokComma, "") && is(i+4, parser.TokIdent, "arguments") && (is(i+5, parser.TokRParen, "") || is(i+5, parser.TokComma, "")):
			copiesArgs = true
		}
	}

	return copiesArgs
}

func collectTagInitVars(text string, dst map[string]bool) {
	bindTags := append([]string{"cfparam"}, outputBindingTagNames...)
	for _, tag := range parser.CFTags(text, bindTags...) {
		if tag.Close {
			continue
		}

		if strings.EqualFold(tag.Name, "cfparam") {
			if raw, ok := tag.Attr("name"); ok {
				recordTagInitName(raw, dst)
				recordParamRoot(raw, dst)
			}

			continue
		}

		for attr := range scriptTagOutputAttrs[strings.ToLower(tag.Name)] {
			if val, ok := tag.Attr(attr); ok {
				recordTagInitName(val, dst)
			}
		}
	}

	collectCustomTagReturnVars(text, 0, func(val string, _ int) {
		recordTagInitName(val, dst)
	})
}

// recordTagInitName records a top-level variable name bound by a tag attribute.
// `args` or `variables.args` / `local.args` initializes `args`, whereas
// `args.foo` only references a nested key and does not initialize `args`.
func recordTagInitName(raw string, dst map[string]bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "#") {
		return
	}

	prefix, after, found := strings.Cut(trimmed, ".")
	if !found {
		dst[strings.ToLower(trimmed)] = true

		return
	}

	if (strings.EqualFold(prefix, "variables") || strings.EqualFold(prefix, "local")) && !strings.Contains(after, ".") {
		dst[strings.ToLower(after)] = true
	}
}

// recordParamRoot records the struct a dotted <cfparam> name creates:
// `<cfparam name="cfg.mode" default="x">` makes cfg a struct when it is
// missing, as `variables.cfg.mode` does, so a later `cfg.other = 1` adds to a
// struct the code created rather than creating one implicitly.
func recordParamRoot(raw string, dst map[string]bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "#") {
		return
	}

	parts := strings.Split(trimmed, ".")
	if len(parts) > 2 && (strings.EqualFold(parts[0], "variables") || strings.EqualFold(parts[0], "local")) {
		parts = parts[1:]
	}

	if len(parts) > 1 && parts[0] != "" {
		dst[strings.ToLower(parts[0])] = true
	}
}

func scanImplicitStructScript(fc *FileContext, text string, baseOffset int, funcName string, initialized, reported map[string]bool) []report.Issue {
	toks := fc.tokens.of(text)

	collectBoundNames(toks, initialized)

	var out []report.Issue

	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if tok.Kind != parser.TokIdent {
			continue
		}

		low := strings.ToLower(tok.Value)

		prevKind := parser.TokEOF
		if i > 0 {
			prevKind = toks[i-1].Kind
		}

		if prevKind == parser.TokDot {
			continue
		}

		// 1. `var name` initializes `name`.
		if low == "var" && i+1 < len(toks) && toks[i+1].Kind == parser.TokIdent {
			initialized[strings.ToLower(toks[i+1].Value)] = true
			i++

			continue
		}

		// 2. `local.name ...`, `variables.name ...` or `arguments.name = ...`
		if low == "arguments" && i+2 < len(toks) && toks[i+1].Kind == parser.TokDot && isDirectAssignLHS(toks, i+2) {
			initialized[strings.ToLower(toks[i+2].Value)] = true
			i += 2

			continue
		}

		if (low == "local" || low == "variables") && i+2 < len(toks) &&
			toks[i+1].Kind == parser.TokDot && toks[i+2].Kind == parser.TokIdent {
			memberTok := toks[i+2]
			memberLow := strings.ToLower(memberTok.Value)

			if isDirectAssignLHS(toks, i+2) {
				initialized[memberLow] = true
			} else if isMemberAssignLHS(toks, i+2) && !initialized[memberLow] && !reported[memberLow] {
				reported[memberLow] = true
				initialized[memberLow] = true

				msg := fmt.Sprintf("Variable %s is implicitly created as a struct without being initialized first.", memberTok.Value)
				out = append(out, issueInFunc(fc, baseOffset+memberTok.Offset, msg, memberTok.Value, funcName))
			}

			i += 2

			continue
		}

		// Skip built-in scopes (request, session, application, form, url, etc.) and keywords.
		if cfmlScopes[low] || cfmlKeywords[low] {
			continue
		}

		// 3. Direct assignment `x = ...` initializes `x`.
		if isDirectAssignLHS(toks, i) {
			initialized[low] = true

			continue
		}

		// 4. Member/indexed assignment `x.y = ...` or `x["y"] = ...` on uninitialized `x`.
		if isMemberAssignLHS(toks, i) && !initialized[low] && !reported[low] {
			reported[low] = true
			initialized[low] = true

			msg := fmt.Sprintf("Variable %s is implicitly created as a struct without being initialized first.", tok.Value)
			out = append(out, issueInFunc(fc, baseOffset+tok.Offset, msg, tok.Value, funcName))
		}
	}

	return out
}

// collectBoundNames adds to dst the names toks bind other than by assignment: a
// closure's parameters, a catch's variable, a for-in loop's, and the one a tag
// written as a call or a statement sets (`cfhttp(result="res")`).
func collectBoundNames(toks []parser.Token, dst map[string]bool) {
	arrows := findArrowParamLParens(toks)

	for i := range toks {
		prev2, prev, next := neighborTokens(toks, i)

		if toks[i].Kind == parser.TokLParen {
			switch {
			case arrows[i], strings.EqualFold(prev.Value, "function"), strings.EqualFold(prev2.Value, "function"):
				collectClosureParamNames(toks, i, dst)
			case strings.EqualFold(prev.Value, "catch"):
				collectCatchVarName(toks, i, dst)
			case strings.EqualFold(prev.Value, "for") && next.Kind == parser.TokIdent && strings.EqualFold(tokAt(toks, i+2).Value, "in"):
				dst[strings.ToLower(next.Value)] = true
			}

			continue
		}

		if toks[i].Kind != parser.TokIdent || prev.Kind == parser.TokDot || next.Kind != parser.TokEquals {
			if toks[i].Kind == parser.TokIdent && prev.Kind != parser.TokDot {
				collectScriptTagOutput(toks, i, dst)
			}

			continue
		}

		if arrow := tokAt(toks, i+2); arrow.Kind == parser.TokGT && arrow.Offset == next.Offset+1 {
			dst[strings.ToLower(toks[i].Value)] = true
		}
	}
}

// collectScriptTagOutput adds to dst the names set by the tag that toks[at]
// writes in script, as a call or as a statement.
func collectScriptTagOutput(toks []parser.Token, at int, dst map[string]bool) {
	attrs := scriptTagOutputAttrs["cf"+strings.TrimPrefix(strings.ToLower(toks[at].Value), "cf")]
	if attrs == nil {
		return
	}

	next := tokAt(toks, at+1)
	call := next.Kind == parser.TokLParen

	if !call && (next.Kind != parser.TokIdent || tokAt(toks, at+2).Kind != parser.TokEquals) {
		return
	}

	depth := 0

	for i := at + 1; i < len(toks); i++ {
		switch toks[i].Kind {
		case parser.TokLParen, parser.TokLBracket:
			depth++
		case parser.TokRParen, parser.TokRBracket:
			depth--

			if depth <= 0 && call {
				return
			}
		case parser.TokSemicolon:
			return
		case parser.TokLBrace:
			if !call {
				return
			}
		case parser.TokIdent:
			if attrs[strings.ToLower(toks[i].Value)] && tokAt(toks, i+1).Kind == parser.TokEquals && tokAt(toks, i+2).Kind == parser.TokString {
				recordTagInitName(unquoteCFMLString(toks[i+2].Value), dst)
			}
		default:
		}
	}
}

// isMemberAssignLHS reports whether toks[idx] is the root of a dotted or indexed
// assignment (`x.y = ...`, `x["y"] = ...`), as opposed to a direct assignment (`x = ...`).
func isMemberAssignLHS(toks []parser.Token, idx int) bool {
	if idx+1 >= len(toks) {
		return false
	}

	next := toks[idx+1].Kind
	if next != parser.TokDot && next != parser.TokLBracket {
		return false
	}

	return isAssignLHS(toks, idx)
}
