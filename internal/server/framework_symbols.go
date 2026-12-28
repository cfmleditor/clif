package server

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

const maxSymbolNestDepth = 16

type fwSymbolScanner struct {
	content string
	lines   parser.LineTable
	toks    []parser.Token
}

func newFWSymbolScanner(content string, lines parser.LineTable) *fwSymbolScanner {
	sc := parser.NewSourceScanner(content)

	var toks []parser.Token

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			break
		}

		toks = append(toks, tok)
	}

	return &fwSymbolScanner{
		content: content,
		lines:   lines,
		toks:    toks,
	}
}

func hasFrameworkPreset(frameworks []string, name string) bool {
	for _, fw := range frameworks {
		if strings.EqualFold(fw, name) {
			return true
		}
	}

	return false
}

// frameworkDocumentSymbols extracts framework-specific outline symbols for the
// active presets. Plain CFML files without matching presets return nil.
func frameworkDocumentSymbols(docURI uri.URI, pr *parser.ParseResult, lines parser.LineTable, frameworks []string) []protocol.DocumentSymbol {
	if len(frameworks) == 0 || pr == nil || pr.Content == "" {
		return nil
	}

	filePath := cfpath.FromURI(string(docURI))
	base := strings.ToLower(filepath.Base(filePath))
	ext := strings.ToLower(filepath.Ext(filePath))

	if ext != ".cfc" {
		return nil
	}

	hasColdBox := hasFrameworkPreset(frameworks, "coldbox")
	hasCommandBox := hasFrameworkPreset(frameworks, "commandbox")
	hasWheels := hasFrameworkPreset(frameworks, "wheels")
	hasTestBox := hasFrameworkPreset(frameworks, "testbox")
	hasFW1 := hasFrameworkPreset(frameworks, "fw1")

	if !hasColdBox && !hasCommandBox && !hasWheels && !hasTestBox && !hasFW1 {
		return nil
	}

	sc := newFWSymbolScanner(pr.Content, lines)
	extendsLow := strings.ToLower(pr.Extends)

	var out []protocol.DocumentSymbol

	if hasColdBox && (base == "router.cfc" || strings.HasSuffix(extendsLow, ".router") || extendsLow == "router") {
		out = append(out, sc.scanColdBoxRouterSymbols(0, len(sc.toks), 0)...)
	}

	if hasColdBox && (base == "coldbox.cfc" || base == "moduleconfig.cfc") {
		out = append(out, sc.scanColdBoxConfigSymbols(base == "moduleconfig.cfc")...)
	}

	if (hasColdBox || hasCommandBox) && (base == "wirebox.cfc" || strings.HasSuffix(extendsLow, ".binder") || extendsLow == "binder") {
		out = append(out, sc.scanWireBoxMappingSymbols(0, len(sc.toks))...)
	}

	if hasFW1 {
		out = append(out, sc.scanFW1DISymbols()...)
	}

	if hasWheels {
		out = append(out, sc.scanWheelsConfigSymbols()...)
	}

	if hasTestBox && isTestBoxSpecFile(base, extendsLow, pr) {
		out = append(out, sc.scanTestBoxSpecSymbols(0, len(sc.toks), 0)...)
	}

	return out
}

// attachFrameworkSymbols merges framework outline symbols into the existing
// document symbol tree, nesting each symbol inside the narrowest enclosing
// method (or component root) whose range contains it.
func attachFrameworkSymbols(roots, extras []protocol.DocumentSymbol) []protocol.DocumentSymbol {
	if len(extras) == 0 {
		return roots
	}

	if len(roots) == 0 {
		return extras
	}

	for i := range extras {
		insertSymbolIntoTree(roots, &extras[i])
	}

	sortSymbols(roots)

	return roots
}

// sortSymbols puts each level in the order it is written.
func sortSymbols(syms []protocol.DocumentSymbol) {
	slices.SortStableFunc(syms, func(a, b protocol.DocumentSymbol) int {
		return cmp.Or(cmp.Compare(a.Range.Start.Line, b.Range.Start.Line), cmp.Compare(a.Range.Start.Character, b.Range.Start.Character))
	})

	for i := range syms {
		sortSymbols(syms[i].Children)
	}
}

func insertSymbolIntoTree(nodes []protocol.DocumentSymbol, sym *protocol.DocumentSymbol) bool {
	for i := range nodes {
		if !rangeContains(nodes[i].Range, sym.Range) {
			continue
		}

		if len(nodes[i].Children) > 0 && insertSymbolIntoTree(nodes[i].Children, sym) {
			return true
		}

		adoptFunctions(&nodes[i], sym)

		nodes[i].Children = append(nodes[i].Children, *sym)

		return true
	}

	return false
}

// adoptFunctions moves parent's functions written inside sym, a describe()
// block say, under it.
func adoptFunctions(parent, sym *protocol.DocumentSymbol) {
	kept := 0

	for i := range parent.Children {
		child := &parent.Children[i]

		if child.Kind == protocol.SymbolKindMethod && rangeContains(sym.Range, child.Range) {
			if !insertSymbolIntoTree(sym.Children, child) {
				sym.Children = append(sym.Children, *child)
			}

			continue
		}

		if kept < i {
			parent.Children[kept] = *child
		}

		kept++
	}

	parent.Children = parent.Children[:kept]
}

func rangeContains(outer, inner protocol.Range) bool {
	return !posBefore(inner.Start, outer.Start) && !posBefore(outer.End, inner.End)
}

func (sc *fwSymbolScanner) makeSymbol(
	name, detail string,
	kind protocol.SymbolKind,
	fullStart, fullEnd, selStart, selEnd int,
	children []protocol.DocumentSymbol,
) protocol.DocumentSymbol {
	if selEnd <= selStart {
		selEnd = min(selStart+1, len(sc.content))
	}

	if fullEnd <= fullStart {
		fullEnd = max(selEnd, fullStart+1)
	}

	selRange := offsetRange(sc.content, sc.lines, selStart, selEnd)
	fullRange := containRange(offsetRange(sc.content, sc.lines, fullStart, fullEnd), selRange)

	// An editor refuses the whole outline over one symbol with no name, and
	// shows a name on one line.
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		name = cmp.Or(detail, "(unnamed)")
	}

	return protocol.DocumentSymbol{
		Name:           name,
		Detail:         strPtr(detail),
		Kind:           kind,
		Range:          fullRange,
		SelectionRange: selRange,
		Children:       children,
	}
}

func tokenEndOffset(tok parser.Token) int {
	return tok.Offset + max(len(tok.Value), 1)
}

func unquoteBounds(tok parser.Token) (start, end int) {
	start = tok.Offset
	end = tokenEndOffset(tok)

	if tok.Kind == parser.TokString && end-start >= 2 {
		start++
		end--
	}

	if end <= start {
		return tok.Offset, tokenEndOffset(tok)
	}

	return start, end
}

// ---------------------------------------------------------------------------
// Call argument parsing helpers
// ---------------------------------------------------------------------------

type parsedCallArg struct {
	name   string // lowercased named arg key, or "" if positional
	start  int    // token index of value start
	end    int    // token index one past value end
	valTok parser.Token
	hasStr bool
	strVal string
}

func (sc *fwSymbolScanner) parseCallArgs(openParen, limit int) (args []parsedCallArg, closeParen int) {
	if openParen >= limit || sc.toks[openParen].Kind != parser.TokLParen {
		return nil, openParen
	}

	closeParen = findMatchingParenTok(sc.toks, openParen, limit)
	if closeParen <= openParen {
		return nil, openParen
	}

	i := openParen + 1
	for i < closeParen {
		if sc.toks[i].Kind == parser.TokComma {
			i++

			continue
		}

		var arg parsedCallArg

		if sc.toks[i].Kind == parser.TokIdent && i+1 < closeParen && sc.toks[i+1].Kind == parser.TokEquals {
			arg.name = strings.ToLower(sc.toks[i].Value)
			i += 2
		}

		arg.start = i
		argEnd := scanArgEnd(sc.toks, i, closeParen)
		arg.end = argEnd

		if arg.start < arg.end {
			arg.valTok = sc.toks[arg.start]
			if arg.end == arg.start+1 && arg.valTok.Kind == parser.TokString {
				if v, ok := unquoteToken(arg.valTok); ok {
					arg.hasStr = true
					arg.strVal = v
				}
			}
		}

		args = append(args, arg)
		i = argEnd

		if i < closeParen && sc.toks[i].Kind == parser.TokComma {
			i++
		}
	}

	return args, closeParen
}

func findMatchingParenTok(toks []parser.Token, openParen, limit int) int {
	depth := 0

	for i := openParen; i < limit; i++ {
		switch toks[i].Kind {
		case parser.TokLParen:
			depth++
		case parser.TokRParen:
			depth--
			if depth == 0 {
				return i
			}
		default:
		}
	}

	return -1
}

func findMatchingBraceTok(toks []parser.Token, openBrace, limit int) int {
	depth := 0

	for i := openBrace; i < limit; i++ {
		switch toks[i].Kind {
		case parser.TokLBrace:
			depth++
		case parser.TokRBrace:
			depth--
			if depth == 0 {
				return i
			}
		default:
		}
	}

	return -1
}

func findMatchingBracketTok(toks []parser.Token, openBracket, limit int) int {
	depth := 0

	for i := openBracket; i < limit; i++ {
		switch toks[i].Kind {
		case parser.TokLBracket:
			depth++
		case parser.TokRBracket:
			depth--
			if depth == 0 {
				return i
			}
		default:
		}
	}

	return -1
}

func scanArgEnd(toks []parser.Token, start, closeParen int) int {
	paren, brace, bracket := 0, 0, 0

	for i := start; i < closeParen; i++ {
		switch toks[i].Kind {
		case parser.TokLParen:
			paren++
		case parser.TokRParen:
			if paren > 0 {
				paren--
			}
		case parser.TokLBrace:
			brace++
		case parser.TokRBrace:
			if brace > 0 {
				brace--
			}
		case parser.TokLBracket:
			bracket++
		case parser.TokRBracket:
			if bracket > 0 {
				bracket--
			}
		case parser.TokComma:
			if paren == 0 && brace == 0 && bracket == 0 {
				return i
			}
		default:
		}
	}

	return closeParen
}

func argStringByNamesOrPos(args []parsedCallArg, pos int, names ...string) (string, parser.Token, bool) {
	for i := range args {
		if args[i].name != "" && args[i].hasStr {
			if slices.Contains(names, args[i].name) {
				return args[i].strVal, args[i].valTok, true
			}
		}
	}

	positional := 0

	for i := range args {
		if args[i].name != "" {
			continue
		}

		if positional == pos && args[i].hasStr {
			return args[i].strVal, args[i].valTok, true
		}

		positional++
	}

	return "", parser.Token{}, false
}

func (sc *fwSymbolScanner) findClosureBody(args []parsedCallArg) (bodyStart, bodyEnd int, ok bool) {
	for i := range args {
		for j := args[i].start; j < args[i].end; j++ {
			if sc.toks[j].Kind == parser.TokLBrace {
				// Closure body: preceded by `)` (function(...) { ... } or (...) => { ... })
				if j > args[i].start && (sc.toks[j-1].Kind == parser.TokRParen || (j >= 2 && sc.toks[j-1].Kind == parser.TokGT && sc.toks[j-2].Kind == parser.TokEquals)) {
					end := findMatchingBraceTok(sc.toks, j, args[i].end)
					if end > j {
						return j + 1, end, true
					}
				}
			}
		}
	}

	return 0, 0, false
}

// ---------------------------------------------------------------------------
// 1. ColdBox Router.cfc symbols
// ---------------------------------------------------------------------------

func (sc *fwSymbolScanner) scanColdBoxRouterSymbols(start, end, depth int) []protocol.DocumentSymbol {
	if depth > maxSymbolNestDepth {
		return nil
	}

	var out []protocol.DocumentSymbol

	for i := start; i < end; i++ {
		tok := sc.toks[i]
		if tok.Kind != parser.TokIdent || i+1 >= end || sc.toks[i+1].Kind != parser.TokLParen {
			continue
		}

		if i > start && sc.toks[i-1].Kind == parser.TokDot {
			continue
		}

		low := strings.ToLower(tok.Value)

		switch low {
		case "group":
			sym, next := sc.scanColdBoxGroup(i, end, depth)
			if sym != nil {
				out = append(out, *sym)
				i = next
			}
		case "route", "get", "post", "put", "patch", "delete", "options", "head", "any", "resources", "addroute":
			sym, next := sc.scanColdBoxRouteCall(i, end, low)
			if sym != nil {
				out = append(out, *sym)
				i = next
			}
		}
	}

	return out
}

func (sc *fwSymbolScanner) scanColdBoxGroup(callIdx, limit, depth int) (*protocol.DocumentSymbol, int) {
	args, closeParen := sc.parseCallArgs(callIdx+1, limit)
	if closeParen <= callIdx+1 {
		return nil, callIdx
	}

	pattern, selTok, hasPattern := argStringByNamesOrPos(args, 0, "pattern")
	if !hasPattern && len(args) > 0 && args[0].start < args[0].end && sc.toks[args[0].start].Kind == parser.TokLBrace {
		pattern, selTok, hasPattern = sc.findStructFieldString(args[0].start, args[0].end, "pattern")
	}

	name := pattern
	if name == "" {
		name = "group"
	}

	selStart, selEnd := sc.toks[callIdx].Offset, tokenEndOffset(sc.toks[callIdx])
	if hasPattern {
		selStart, selEnd = unquoteBounds(selTok)
	}

	var children []protocol.DocumentSymbol
	if bodyStart, bodyEnd, ok := sc.findClosureBody(args); ok {
		children = sc.scanColdBoxRouterSymbols(bodyStart, bodyEnd, depth+1)
	}

	sym := sc.makeSymbol(
		name,
		"route group",
		protocol.SymbolKindNamespace,
		sc.toks[callIdx].Offset,
		tokenEndOffset(sc.toks[closeParen]),
		selStart,
		selEnd,
		children,
	)

	return &sym, closeParen
}

func (sc *fwSymbolScanner) scanColdBoxRouteCall(callIdx, limit int, low string) (*protocol.DocumentSymbol, int) {
	args, closeParen := sc.parseCallArgs(callIdx+1, limit)
	if closeParen <= callIdx+1 {
		return nil, callIdx
	}

	pattern, selTok, hasPattern := argStringByNamesOrPos(args, 0, "pattern", "resource")
	target, _, _ := argStringByNamesOrPos(args, 1, "target", "handler", "action", "view")
	asName, _, _ := argStringByNamesOrPos(args, -1, "as", "name")

	// Walk chained calls: `.to("users.show").as("users.show")`
	chainEnd := closeParen
	cur := closeParen + 1

	for cur+2 < limit && sc.toks[cur].Kind == parser.TokDot &&
		sc.toks[cur+1].Kind == parser.TokIdent && sc.toks[cur+2].Kind == parser.TokLParen {
		chainName := strings.ToLower(sc.toks[cur+1].Value)

		cArgs, cClose := sc.parseCallArgs(cur+2, limit)
		if cClose <= cur+2 {
			break
		}

		switch chainName {
		case "as":
			if v, _, ok := argStringByNamesOrPos(cArgs, 0, "name"); ok {
				asName = v
			}
		case "to", "tohandler", "toaction", "toview", "toredirectto":
			if v, _, ok := argStringByNamesOrPos(cArgs, 0, "target", "handler", "action", "view"); ok && target == "" {
				target = v
			}
		}

		chainEnd = cClose
		cur = cClose + 1
	}

	if !hasPattern && asName == "" {
		return nil, closeParen
	}

	label := formatColdBoxRouteName(low, pattern, asName)

	selStart, selEnd := sc.toks[callIdx].Offset, tokenEndOffset(sc.toks[callIdx])
	if hasPattern {
		selStart, selEnd = unquoteBounds(selTok)
	}

	detail := target
	if detail == "" {
		detail = low
	}

	sym := sc.makeSymbol(
		label,
		detail,
		protocol.SymbolKindInterface,
		sc.toks[callIdx].Offset,
		tokenEndOffset(sc.toks[chainEnd]),
		selStart,
		selEnd,
		nil,
	)

	return &sym, chainEnd
}

func formatColdBoxRouteName(low, pattern, asName string) string {
	var base string

	// `route( "" )` is the site's front page.
	if pattern == "" && asName == "" {
		pattern = "/"
	}

	switch low {
	case "resources":
		if strings.HasPrefix(pattern, "/") {
			base = "resources " + pattern
		} else {
			base = "resources /" + pattern
		}
	case "route", "any", "addroute":
		base = pattern
	default:
		base = strings.ToUpper(low) + " " + pattern
	}

	base = strings.TrimSpace(base)
	if asName != "" {
		if base == "" {
			return asName
		}

		return base + " (" + asName + ")"
	}

	return base
}

func (sc *fwSymbolScanner) findStructFieldString(openBrace, limit int, field string) (string, parser.Token, bool) {
	closeBrace := findMatchingBraceTok(sc.toks, openBrace, limit)
	if closeBrace <= openBrace {
		return "", parser.Token{}, false
	}

	for i := openBrace + 1; i+2 < closeBrace; i++ {
		if sc.toks[i].Kind == parser.TokLBrace {
			if end := findMatchingBraceTok(sc.toks, i, closeBrace); end > i {
				i = end
			}

			continue
		}

		key, ok := unquoteToken(sc.toks[i])
		if ok && strings.EqualFold(key, field) &&
			(sc.toks[i+1].Kind == parser.TokColon || sc.toks[i+1].Kind == parser.TokEquals) &&
			sc.toks[i+2].Kind == parser.TokString {
			if val, ok := unquoteToken(sc.toks[i+2]); ok {
				return val, sc.toks[i+2], true
			}
		}
	}

	return "", parser.Token{}, false
}

// ---------------------------------------------------------------------------
// 2. ColdBox ColdBox.cfc / ModuleConfig.cfc & WireBox mappings
// ---------------------------------------------------------------------------

func (sc *fwSymbolScanner) scanColdBoxConfigSymbols(isModule bool) []protocol.DocumentSymbol {
	n := len(sc.toks)

	var out []protocol.DocumentSymbol

	for i := 0; i < n; i++ {
		tok := sc.toks[i]
		if tok.Kind != parser.TokIdent {
			continue
		}

		// WireBox mappings inside ModuleConfig.cfc / ColdBox.cfc (`binder.map("x").to("...")`)
		if strings.EqualFold(tok.Value, "map") || strings.EqualFold(tok.Value, "mapPath") || strings.EqualFold(tok.Value, "mapDirectory") {
			if i+1 < n && sc.toks[i+1].Kind == parser.TokLParen {
				if sym, next := sc.scanWireBoxMappingAt(i, n); sym != nil {
					out = append(out, *sym)
					i = next

					continue
				}
			}
		}

		if i > 0 && sc.toks[i-1].Kind == parser.TokDot {
			continue
		}

		// `structAppend(settings|coldbox, { ... })`
		if strings.EqualFold(tok.Value, "structAppend") && i+1 < n && sc.toks[i+1].Kind == parser.TokLParen {
			syms, next := sc.scanColdBoxStructAppendSymbols(i, isModule)
			if len(syms) > 0 {
				out = append(out, syms...)
				i = next

				continue
			}
		}

		// `[variables.]settings = { ... }`, `[variables.]coldbox = { ... }`, `[variables.]interceptors = [ ... ]`, etc.
		syms, next := sc.scanColdBoxConfigAssignment(i, isModule)
		if len(syms) > 0 {
			out = append(out, syms...)
			i = next
		}
	}

	return out
}

func (sc *fwSymbolScanner) scanColdBoxStructAppendSymbols(callIdx int, isModule bool) ([]protocol.DocumentSymbol, int) {
	n := len(sc.toks)
	args, closeParen := sc.parseCallArgs(callIdx+1, n)

	if len(args) < 2 || args[0].start >= args[0].end || args[1].start >= args[1].end {
		return nil, callIdx
	}

	root := sc.configTargetRoot(args[0].start, args[0].end, isModule)
	if root == "" || sc.toks[args[1].start].Kind != parser.TokLBrace {
		return nil, callIdx
	}

	syms, _ := sc.scanStructKeySymbols(args[1].start, args[1].end, root, 0)

	return syms, closeParen
}

func (sc *fwSymbolScanner) configTargetRoot(start, end int, isModule bool) string {
	i := start
	if i < end && sc.toks[i].Kind == parser.TokIdent && strings.EqualFold(sc.toks[i].Value, "variables") {
		if i+2 >= end || sc.toks[i+1].Kind != parser.TokDot {
			return ""
		}

		i += 2
	}

	if i >= end || sc.toks[i].Kind != parser.TokIdent {
		return ""
	}

	low := strings.ToLower(sc.toks[i].Value)
	switch low {
	case "settings":
		return "setting"
	case "coldbox":
		if !isModule {
			return "coldbox setting"
		}
	case "modulesettings":
		if !isModule {
			return "module setting"
		}
	}

	return ""
}

func (sc *fwSymbolScanner) scanColdBoxConfigAssignment(start int, isModule bool) ([]protocol.DocumentSymbol, int) {
	n := len(sc.toks)
	i := start

	if strings.EqualFold(sc.toks[i].Value, "variables") {
		if i+2 >= n || sc.toks[i+1].Kind != parser.TokDot || sc.toks[i+2].Kind != parser.TokIdent {
			return nil, start
		}

		i += 2
	}

	root := strings.ToLower(sc.toks[i].Value)
	i++

	switch root {
	case "settings", "coldbox", "modulesettings":
		if isModule && root != "settings" {
			return nil, start
		}

		detail := "setting"

		switch root {
		case "coldbox":
			detail = "coldbox setting"
		case "modulesettings":
			detail = "module setting"
		}

		return sc.scanColdBoxSettingAssignRHS(start, i, detail)

	case "interceptors":
		if i >= n || sc.toks[i].Kind != parser.TokEquals || i+1 >= n || sc.toks[i+1].Kind != parser.TokLBracket {
			return nil, start
		}

		return sc.scanColdBoxInterceptorsArray(i + 1)
	}

	return nil, start
}

func (sc *fwSymbolScanner) scanColdBoxSettingAssignRHS(stmtStart, idx int, detail string) ([]protocol.DocumentSymbol, int) {
	n := len(sc.toks)

	// Whole struct: `settings = { ... }`
	if idx < n && sc.toks[idx].Kind == parser.TokEquals && idx+1 < n && sc.toks[idx+1].Kind == parser.TokLBrace {
		return sc.scanStructKeySymbols(idx+1, n, detail, 0)
	}

	// Dotted assignment: `settings.foo = ...` or `settings.db.host = ...`
	var parts []string

	var keyTok parser.Token

	i := idx
	for i+2 < n {
		width := 0

		switch {
		case sc.toks[i].Kind == parser.TokDot && sc.toks[i+1].Kind == parser.TokIdent:
			width = 2
		case sc.toks[i].Kind == parser.TokLBracket && sc.toks[i+1].Kind == parser.TokString && sc.toks[i+2].Kind == parser.TokRBracket:
			width = 3
		}

		if width == 0 {
			break
		}

		keyTok = sc.toks[i+1]
		i += width

		key, ok := unquoteToken(keyTok)
		if !ok {
			return nil, stmtStart
		}

		parts = append(parts, key)
	}

	if len(parts) == 0 || i >= n || sc.toks[i].Kind != parser.TokEquals {
		return nil, stmtStart
	}

	valStart := i + 1
	if valStart >= n {
		return nil, stmtStart
	}

	var children []protocol.DocumentSymbol

	var endIdx int
	if sc.toks[valStart].Kind == parser.TokLBrace {
		children, endIdx = sc.scanStructKeySymbols(valStart, n, detail, 1)
	} else {
		endIdx = sc.skipSimpleExpr(valStart, n)
	}

	selStart, selEnd := unquoteBounds(keyTok)
	sym := sc.makeSymbol(
		strings.Join(parts, "."),
		detail,
		protocol.SymbolKindKey,
		sc.toks[stmtStart].Offset,
		tokenEndOffset(sc.toks[min(endIdx, n-1)]),
		selStart,
		selEnd,
		children,
	)

	return []protocol.DocumentSymbol{sym}, endIdx
}

func (sc *fwSymbolScanner) scanStructKeySymbols(openBrace, limit int, detail string, depth int) ([]protocol.DocumentSymbol, int) {
	if depth > maxSymbolNestDepth || openBrace >= limit || sc.toks[openBrace].Kind != parser.TokLBrace {
		return nil, openBrace
	}

	closeBrace := findMatchingBraceTok(sc.toks, openBrace, limit)
	if closeBrace <= openBrace {
		return nil, openBrace
	}

	var out []protocol.DocumentSymbol

	i := openBrace + 1

	for i < closeBrace {
		if sc.toks[i].Kind == parser.TokComma {
			i++

			continue
		}

		keyTok := sc.toks[i]

		key, ok := unquoteToken(keyTok)
		if !ok || i+1 >= closeBrace || (sc.toks[i+1].Kind != parser.TokColon && sc.toks[i+1].Kind != parser.TokEquals) {
			break
		}

		valStart := i + 2
		if valStart >= closeBrace {
			break
		}

		var children []protocol.DocumentSymbol

		var entryEnd int

		if sc.toks[valStart].Kind == parser.TokLBrace {
			children, entryEnd = sc.scanStructKeySymbols(valStart, closeBrace, detail, depth+1)
			i = entryEnd + 1
		} else {
			entryEnd = scanArgEnd(sc.toks, valStart, closeBrace)
			if entryEnd > valStart {
				entryEnd--
			}

			i = entryEnd + 1
		}

		selStart, selEnd := unquoteBounds(keyTok)
		out = append(out, sc.makeSymbol(
			key,
			detail,
			protocol.SymbolKindKey,
			keyTok.Offset,
			tokenEndOffset(sc.toks[min(entryEnd, closeBrace)]),
			selStart,
			selEnd,
			children,
		))
	}

	return out, closeBrace
}

func (sc *fwSymbolScanner) scanColdBoxInterceptorsArray(openBracket int) ([]protocol.DocumentSymbol, int) {
	n := len(sc.toks)

	closeBracket := findMatchingBracketTok(sc.toks, openBracket, n)
	if closeBracket <= openBracket {
		return nil, openBracket
	}

	var out []protocol.DocumentSymbol

	for i := openBracket + 1; i < closeBracket; i++ {
		if sc.toks[i].Kind != parser.TokLBrace {
			continue
		}

		closeBrace := findMatchingBraceTok(sc.toks, i, closeBracket)
		if closeBrace <= i {
			break
		}

		classVal, classTok, hasClass := sc.findStructFieldString(i, closeBrace+1, "class")
		nameVal, nameTok, hasName := sc.findStructFieldString(i, closeBrace+1, "name")

		label := classVal
		selTok := classTok
		detail := "interceptor"

		if hasName {
			label = nameVal
			selTok = nameTok

			if hasClass {
				detail = classVal
			}
		}

		if label != "" {
			selStart, selEnd := unquoteBounds(selTok)
			out = append(out, sc.makeSymbol(
				label,
				detail,
				protocol.SymbolKindEvent,
				sc.toks[i].Offset,
				tokenEndOffset(sc.toks[closeBrace]),
				selStart,
				selEnd,
				nil,
			))
		}

		i = closeBrace
	}

	return out, closeBracket
}

// ---------------------------------------------------------------------------
// 3. WireBox binder & FW/1 DI/1 mapping symbols
// ---------------------------------------------------------------------------

func (sc *fwSymbolScanner) scanWireBoxMappingSymbols(start, end int) []protocol.DocumentSymbol {
	var out []protocol.DocumentSymbol

	for i := start; i < end; i++ {
		if sc.toks[i].Kind != parser.TokIdent || i+1 >= end || sc.toks[i+1].Kind != parser.TokLParen {
			continue
		}

		if sym, next := sc.scanWireBoxMappingAt(i, end); sym != nil {
			out = append(out, *sym)
			i = next
		}
	}

	return out
}

func (sc *fwSymbolScanner) scanWireBoxMappingAt(callIdx, limit int) (*protocol.DocumentSymbol, int) {
	low := strings.ToLower(sc.toks[callIdx].Value)
	if low != "map" && low != "mappath" && low != "mapdirectory" {
		return nil, callIdx
	}

	args, closeParen := sc.parseCallArgs(callIdx+1, limit)
	if closeParen <= callIdx+1 {
		return nil, callIdx
	}

	id, idTok, ok := argStringByNamesOrPos(args, 0, "alias", "path", "packagePath")
	if !ok || id == "" {
		return nil, callIdx
	}

	target := ""
	chainEnd := closeParen
	cur := closeParen + 1

	for cur+2 < limit && sc.toks[cur].Kind == parser.TokDot &&
		sc.toks[cur+1].Kind == parser.TokIdent && sc.toks[cur+2].Kind == parser.TokLParen {
		cName := strings.ToLower(sc.toks[cur+1].Value)

		cArgs, cClose := sc.parseCallArgs(cur+2, limit)
		if cClose <= cur+2 {
			break
		}

		switch cName {
		case "to", "todsl", "toprovider", "tofactorymethod":
			if v, _, found := argStringByNamesOrPos(cArgs, 0, "path", "dsl", "provider"); found && target == "" {
				target = v
			}
		}

		chainEnd = cClose
		cur = cClose + 1
	}

	detail := target
	if detail == "" {
		detail = "wirebox " + low
	}

	selStart, selEnd := unquoteBounds(idTok)
	sym := sc.makeSymbol(
		id,
		detail,
		protocol.SymbolKindStruct,
		sc.toks[callIdx].Offset,
		tokenEndOffset(sc.toks[chainEnd]),
		selStart,
		selEnd,
		nil,
	)

	return &sym, chainEnd
}

func (sc *fwSymbolScanner) scanFW1DISymbols() []protocol.DocumentSymbol {
	n := len(sc.toks)

	var out []protocol.DocumentSymbol

	for i := 0; i < n; i++ {
		if sc.toks[i].Kind != parser.TokIdent || i+1 >= n || sc.toks[i+1].Kind != parser.TokLParen {
			continue
		}

		low := strings.ToLower(sc.toks[i].Value)
		if low != "declare" && low != "declarebean" && low != "addbean" {
			continue
		}

		args, closeParen := sc.parseCallArgs(i+1, n)
		if closeParen <= i+1 {
			continue
		}

		beanID, idTok, ok := argStringByNamesOrPos(args, 0, "alias", "beanName")
		if !ok || beanID == "" {
			continue
		}

		target, _, _ := argStringByNamesOrPos(args, 1, "dottedPath", "beanValue")
		chainEnd := closeParen
		cur := closeParen + 1

		for cur+2 < n && sc.toks[cur].Kind == parser.TokDot &&
			sc.toks[cur+1].Kind == parser.TokIdent && sc.toks[cur+2].Kind == parser.TokLParen {
			cName := strings.ToLower(sc.toks[cur+1].Value)

			cArgs, cClose := sc.parseCallArgs(cur+2, n)
			if cClose <= cur+2 {
				break
			}

			if cName == "instanceof" || cName == "asvalue" {
				if v, _, found := argStringByNamesOrPos(cArgs, 0, "dottedPath"); found && target == "" {
					target = v
				}
			}

			chainEnd = cClose
			cur = cClose + 1
		}

		detail := target
		if detail == "" {
			detail = "di/1 bean"
		}

		selStart, selEnd := unquoteBounds(idTok)
		out = append(out, sc.makeSymbol(
			beanID,
			detail,
			protocol.SymbolKindStruct,
			sc.toks[i].Offset,
			tokenEndOffset(sc.toks[chainEnd]),
			selStart,
			selEnd,
			nil,
		))

		i = chainEnd
	}

	return out
}

// ---------------------------------------------------------------------------
// 4. Wheels model & controller config() symbols
// ---------------------------------------------------------------------------

func (sc *fwSymbolScanner) scanWheelsConfigSymbols() []protocol.DocumentSymbol {
	bodyStart, bodyEnd, ok := sc.findMethodBody("config")
	if !ok {
		return nil
	}

	var out []protocol.DocumentSymbol

	for i := bodyStart; i < bodyEnd; i++ {
		tok := sc.toks[i]
		if tok.Kind != parser.TokIdent || i+1 >= bodyEnd || sc.toks[i+1].Kind != parser.TokLParen {
			continue
		}

		if i > bodyStart && sc.toks[i-1].Kind == parser.TokDot {
			continue
		}

		if sym, next := sc.scanWheelsConfigCall(i, bodyEnd); sym != nil {
			out = append(out, *sym)
			i = next
		}
	}

	return out
}

func (sc *fwSymbolScanner) findMethodBody(methodName string) (bodyStart, bodyEnd int, ok bool) {
	n := len(sc.toks)

	for i := range n {
		if sc.toks[i].Kind == parser.TokIdent && strings.EqualFold(sc.toks[i].Value, "function") &&
			i+1 < n && sc.toks[i+1].Kind == parser.TokIdent && strings.EqualFold(sc.toks[i+1].Value, methodName) {
			if i+2 < n && sc.toks[i+2].Kind == parser.TokLParen {
				closeParen := findMatchingParenTok(sc.toks, i+2, n)
				if closeParen > i+2 && closeParen+1 < n && sc.toks[closeParen+1].Kind == parser.TokLBrace {
					closeBrace := findMatchingBraceTok(sc.toks, closeParen+1, n)
					if closeBrace > closeParen+1 {
						return closeParen + 2, closeBrace, true
					}
				}
			}
		}
	}

	return 0, 0, false
}

func (sc *fwSymbolScanner) scanWheelsConfigCall(callIdx, limit int) (*protocol.DocumentSymbol, int) {
	fnName := sc.toks[callIdx].Value
	low := strings.ToLower(fnName)

	kind, detail, argNames := classifyWheelsConfigCall(low)
	if kind == 0 {
		return nil, callIdx
	}

	args, closeParen := sc.parseCallArgs(callIdx+1, limit)
	if closeParen <= callIdx+1 {
		return nil, callIdx
	}

	argVal, argTok, hasArg := argStringByNamesOrPos(args, 0, argNames...)

	label := fnName
	if hasArg && argVal != "" {
		label = fnName + " " + argVal
	}

	// Enrich detail for property(column=...) or filters(only=...)
	switch low {
	case "property":
		if col, _, ok := argStringByNamesOrPos(args, -1, "column", "sql"); ok && col != "" {
			detail = col
		}
	case "filters":
		if only, _, ok := argStringByNamesOrPos(args, -1, "only"); ok && only != "" {
			detail = "filter (only: " + only + ")"
		} else if except, _, ok := argStringByNamesOrPos(args, -1, "except"); ok && except != "" {
			detail = "filter (except: " + except + ")"
		}
	}

	selStart, selEnd := sc.toks[callIdx].Offset, tokenEndOffset(sc.toks[callIdx])
	if hasArg && argVal != "" {
		selStart, selEnd = unquoteBounds(argTok)
	}

	sym := sc.makeSymbol(
		label,
		detail,
		kind,
		sc.toks[callIdx].Offset,
		tokenEndOffset(sc.toks[closeParen]),
		selStart,
		selEnd,
		nil,
	)

	return &sym, closeParen
}

func classifyWheelsConfigCall(low string) (kind protocol.SymbolKind, detail string, argNames []string) {
	switch low {
	case "hasmany", "hasone", "belongsto":
		return protocol.SymbolKindField, "association", []string{"name"}

	case "validatespresenceof", "validatesuniquenessof", "validatesformatof",
		"validateslengthof", "validatesnumericalityof", "validatesinclusionof",
		"validatesexclusionof", "validatesconfirmationof":
		return protocol.SymbolKindConstant, "validation", []string{"properties", "property"}

	case "validate", "validateoncreate", "validateonupdate":
		return protocol.SymbolKindConstant, "validation", []string{"methods", "method"}

	case "beforevalidation", "aftervalidation",
		"beforevalidationoncreate", "aftervalidationoncreate",
		"beforevalidationonupdate", "aftervalidationonupdate",
		"beforesave", "aftersave",
		"beforecreate", "aftercreate",
		"beforeupdate", "afterupdate",
		"beforedelete", "afterdelete",
		"afterfind", "afterinitialization", "afternew":
		return protocol.SymbolKindEvent, "callback", []string{"methods", "method"}

	case "property":
		return protocol.SymbolKindProperty, "property mapping", []string{"name"}

	case "table", "datasource":
		return protocol.SymbolKindProperty, "model mapping", []string{"name"}

	case "filters":
		return protocol.SymbolKindEvent, "filter", []string{"through"}

	case "provides":
		return protocol.SymbolKindEnumMember, "provides", []string{"formats"}

	case "verifies":
		return protocol.SymbolKindConstant, "verifies", []string{"only", "except"}
	}

	return 0, "", nil
}

// ---------------------------------------------------------------------------
// 5. TestBox spec tree symbols (describe / feature / story / given / when / it / then)
// ---------------------------------------------------------------------------

func isTestBoxSpecFile(base, extendsLow string, pr *parser.ParseResult) bool {
	if strings.Contains(extendsLow, "basespec") || strings.Contains(extendsLow, "basetestcase") {
		return true
	}

	if strings.HasSuffix(base, "spec.cfc") || strings.HasSuffix(base, "test.cfc") {
		return true
	}

	for i := range pr.Funcs {
		if strings.EqualFold(pr.Funcs[i].Name, "run") {
			return true
		}
	}

	return false
}

func (sc *fwSymbolScanner) scanTestBoxSpecSymbols(start, end, depth int) []protocol.DocumentSymbol {
	if depth > maxSymbolNestDepth {
		return nil
	}

	var out []protocol.DocumentSymbol

	for i := start; i < end; i++ {
		tok := sc.toks[i]
		if tok.Kind != parser.TokIdent || i+1 >= end || sc.toks[i+1].Kind != parser.TokLParen {
			continue
		}

		if i > start && sc.toks[i-1].Kind == parser.TokDot {
			continue
		}

		low := strings.ToLower(tok.Value)

		switch low {
		case "describe", "xdescribe", "fdescribe", "feature", "story", "given", "when", "scenario":
			sym, next := sc.scanTestBoxBlock(i, end, depth, low, protocol.SymbolKindNamespace, true)
			if sym != nil {
				out = append(out, *sym)
				i = next
			}
		case "it", "xit", "fit", "then":
			sym, next := sc.scanTestBoxBlock(i, end, depth, low, protocol.SymbolKindFunction, false)
			if sym != nil {
				out = append(out, *sym)
				i = next
			}
		case "beforeeach", "aftereach", "aroundeach", "beforeall", "afterall":
			if depth > 0 {
				sym, next := sc.scanTestBoxLifecycle(i, end, tok.Value)
				if sym != nil {
					out = append(out, *sym)
					i = next
				}
			}
		}
	}

	return out
}

func (sc *fwSymbolScanner) scanTestBoxBlock(callIdx, limit, depth int, callName string, kind protocol.SymbolKind, recurse bool) (*protocol.DocumentSymbol, int) {
	args, closeParen := sc.parseCallArgs(callIdx+1, limit)
	if closeParen <= callIdx+1 {
		return nil, callIdx
	}

	title, titleTok, hasTitle := argStringByNamesOrPos(args, 0, "title", "spec", "story", "feature", "given", "when", "then")
	if !hasTitle || title == "" {
		return nil, callIdx
	}

	var children []protocol.DocumentSymbol

	if recurse {
		if bodyStart, bodyEnd, ok := sc.findClosureBody(args); ok {
			children = sc.scanTestBoxSpecSymbols(bodyStart, bodyEnd, depth+1)
		}
	}

	selStart, selEnd := unquoteBounds(titleTok)
	sym := sc.makeSymbol(
		title,
		callName,
		kind,
		sc.toks[callIdx].Offset,
		tokenEndOffset(sc.toks[closeParen]),
		selStart,
		selEnd,
		children,
	)

	return &sym, closeParen
}

func (sc *fwSymbolScanner) scanTestBoxLifecycle(callIdx, limit int, fnName string) (*protocol.DocumentSymbol, int) {
	_, closeParen := sc.parseCallArgs(callIdx+1, limit)
	if closeParen <= callIdx+1 {
		return nil, callIdx
	}

	sym := sc.makeSymbol(
		fnName,
		"lifecycle",
		protocol.SymbolKindEvent,
		sc.toks[callIdx].Offset,
		tokenEndOffset(sc.toks[closeParen]),
		sc.toks[callIdx].Offset,
		tokenEndOffset(sc.toks[callIdx]),
		nil,
	)

	return &sym, closeParen
}

func (sc *fwSymbolScanner) skipSimpleExpr(start, limit int) int {
	paren, brace, bracket := 0, 0, 0
	i := start

	for i < limit {
		k := sc.toks[i].Kind
		if paren == 0 && brace == 0 && bracket == 0 {
			if k == parser.TokSemicolon || k == parser.TokRBrace {
				if i > start {
					return i - 1
				}

				return start
			}

			if i > start && sc.toks[i].Line > sc.toks[i-1].Line {
				return i - 1
			}
		}

		switch k {
		case parser.TokLParen:
			paren++
		case parser.TokRParen:
			if paren > 0 {
				paren--
			}
		case parser.TokLBrace:
			brace++
		case parser.TokRBrace:
			if brace > 0 {
				brace--
			}
		case parser.TokLBracket:
			bracket++
		case parser.TokRBracket:
			if bracket > 0 {
				bracket--
			}
		default:
		}

		i++
	}

	return max(i-1, start)
}
