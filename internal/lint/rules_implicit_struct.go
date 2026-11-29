package lint

import (
	"cmp"
	"fmt"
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

	// For .cfc files, pre-seed component properties and file-scope declarations.
	compInit := collectComponentInitVars(fc)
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

		// Parameters & <cfargument>/<cfcatch> are initialized.
		if pText := sp.ParamsText(src); pText != "" {
			collectScriptParamNames(pText, initialized)
		}

		for _, tag := range parser.CFTags(body, "cfargument", "cfcatch") {
			if tag.Close {
				continue
			}

			if name, ok := tag.Attr("name"); ok && strings.TrimSpace(name) != "" {
				initialized[strings.ToLower(strings.TrimSpace(name))] = true
			}
		}

		collectTagInitVars(body, initialized)

		reported := map[string]bool{}

		if sp.Params >= 0 {
			out = append(out, scanImplicitStructScript(fc, body, sp.Body, sp.Name, initialized, reported)...)
		} else {
			// The <cfscript> blocks and the <cfset> tags, in the order they are
			// written, so a `<cfset var x = ArrayNew(1)>` initializes x for a
			// script block after it. Scanning every script block before any
			// cfset reported `x[i] = ...` in the block as an implicit struct.
			type piece struct {
				text string
				at   int
			}

			var pieces []piece

			for _, r := range parser.ClassifyRegions(body) {
				if r.Kind == parser.RegionScript {
					pieces = append(pieces, piece{r.Text, r.Offset})
				}
			}

			for _, tag := range parser.CFTags(body, "cfset", "cfif", "cfelseif", "cfreturn") {
				if tag.Close || !strings.EqualFold(tag.Name, "cfset") {
					continue
				}

				txt := tag.Text()
				if len(txt) <= len(tag.Name)+2 {
					continue
				}

				innerStart := len(tag.Name) + 1
				pieces = append(pieces, piece{txt[innerStart : len(txt)-1], tag.Start + innerStart})
			}

			slices.SortStableFunc(pieces, func(a, b piece) int { return cmp.Compare(a.at, b.at) })

			for _, pc := range pieces {
				out = append(out, scanImplicitStructScript(fc, pc.text, sp.Body+pc.at, sp.Name, initialized, reported)...)
			}
		}
	}

	return out
}

func checkImplicitStructInCFM(fc *FileContext, src string) []report.Issue {
	initialized := map[string]bool{}
	collectTagInitVars(src, initialized)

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

func collectComponentInitVars(fc *FileContext) map[string]bool {
	vars := map[string]bool{}
	src := fc.Text()

	for _, v := range fc.ParseResult().AllVars() {
		if v.FuncStart < 0 && (v.Scope == parser.ScopeVariables || v.Scope == parser.ScopeThis) {
			vars[strings.ToLower(v.Name)] = true
		}
	}

	for _, tag := range parser.CFTags(src, "cfproperty") {
		if !tag.Close {
			if name, ok := tag.Attr("name"); ok && strings.TrimSpace(name) != "" {
				vars[strings.ToLower(strings.TrimSpace(name))] = true
			}
		}
	}

	return vars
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

func scanImplicitStructScript(fc *FileContext, text string, baseOffset int, funcName string, initialized, reported map[string]bool) []report.Issue {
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

		// 2. `local.name ...` or `variables.name ...`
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
