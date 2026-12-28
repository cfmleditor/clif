package server

import (
	"fmt"
	"path/filepath"
	"strings"

	"go.lsp.dev/protocol"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

type settingCompMode uint8

const (
	settingCompNone settingCompMode = iota
	settingCompColdBoxApp
	settingCompColdBoxModule
	settingCompColdBoxModuleKey
	settingCompColdBoxInjectDSL
	settingCompWheels
)

type settingCompCtx struct {
	mode      settingCompMode
	module    string // populated for settingCompColdBoxModuleKey
	prefix    string // text already typed inside the replacement span
	editStart int    // byte column on cursor line where replacement begins, or -1
}

type settingTargetKind uint8

const (
	settingTargetNone settingTargetKind = iota
	settingTargetColdBoxApp
	settingTargetColdBoxModule
	settingTargetColdBoxModuleKey
	settingTargetWheels
)

type settingTarget struct {
	kind   settingTargetKind
	key    string
	module string
}

// ---------------------------------------------------------------------------
// Completion detection & item generation
// ---------------------------------------------------------------------------

func (s *Server) settingCompletionContext(content string, line, char int) settingCompCtx {
	hasColdBox := s.hasFramework("coldbox")
	hasWheels := s.hasFramework("wheels")

	if !hasColdBox && !hasWheels {
		return settingCompCtx{}
	}

	lineText := routeLineAt(content, line)
	if char < 0 || char > len(lineText) {
		return settingCompCtx{}
	}

	before := lineText[:char]

	if hasColdBox {
		if ctx := coldBoxInjectCompletionContext(before); ctx.mode != settingCompNone {
			return ctx
		}
	}

	return settingCallCompletionContext(before, hasColdBox, hasWheels)
}

// coldBoxDSL is an injection as `coldbox:…` when it is written with WireBox's
// other name for that, `box:…`, and how much longer that makes it.
func coldBoxDSL(inject string) (dsl string, longer int) {
	if lex.HasPrefixFold(inject, "box:") {
		return "cold" + inject, len("cold")
	}

	return inject, 0
}

func coldBoxInjectCompletionContext(before string) settingCompCtx {
	// Match `inject = "coldbox:..."` or `inject='coldbox:...'` (CFScript property or <cfproperty>).
	quoteIdx, quoteChar := openStringQuoteOnLine(before)
	if quoteIdx < 0 {
		return settingCompCtx{}
	}

	attrName := attrNameBeforeQuote(before[:quoteIdx])
	if !strings.EqualFold(attrName, "inject") {
		return settingCompCtx{}
	}

	val, alias := coldBoxDSL(before[quoteIdx+1:])
	quoteIdx -= alias

	if strings.ContainsRune(val, '#') || quoteChar == 0 {
		return settingCompCtx{}
	}

	low := strings.ToLower(val)

	// `coldbox:setting:...`
	const settingPrefix = "coldbox:setting:"
	if strings.HasPrefix(low, settingPrefix) {
		rest := val[len(settingPrefix):]
		if at := strings.LastIndexByte(rest, '@'); at >= 0 {
			return settingCompCtx{
				mode:      settingCompColdBoxModule,
				prefix:    rest[at+1:],
				editStart: quoteIdx + 1 + len(settingPrefix) + at + 1,
			}
		}

		return settingCompCtx{
			mode:      settingCompColdBoxApp,
			prefix:    rest,
			editStart: quoteIdx + 1 + len(settingPrefix),
		}
	}

	// `coldbox:moduleSettings:...` or `coldbox:moduleConfig:...`
	for _, pfx := range []string{"coldbox:modulesettings:", "coldbox:moduleconfig:"} {
		if strings.HasPrefix(low, pfx) {
			rest := val[len(pfx):]
			if colon := strings.IndexByte(rest, ':'); colon >= 0 {
				mod := rest[:colon]
				keyPfx := rest[colon+1:]

				return settingCompCtx{
					mode:      settingCompColdBoxModuleKey,
					module:    mod,
					prefix:    keyPfx,
					editStart: quoteIdx + 1 + len(pfx) + colon + 1,
				}
			}

			return settingCompCtx{
				mode:      settingCompColdBoxModule,
				prefix:    rest,
				editStart: quoteIdx + 1 + len(pfx),
			}
		}
	}

	// `coldbox:` prefix suggestions
	if strings.HasPrefix(low, "coldbox:") {
		return settingCompCtx{
			mode:      settingCompColdBoxInjectDSL,
			prefix:    val,
			editStart: quoteIdx + 1 + alias,
		}
	}

	return settingCompCtx{}
}

// moduleOfSettingArg is the module of `getModuleSettings( "cbauth", "key" )`
// when the argument asked about is the key; "" for any other.
func moduleOfSettingArg(fnName, args string, argIdx int, namedArg string) string {
	if !strings.EqualFold(fnName, "getModuleSettings") ||
		namedArg == "" && argIdx != 1 || namedArg != "" && !strings.EqualFold(namedArg, "setting") {
		return ""
	}

	return extractFirstStringArg(args, "module", "name")
}

func settingCallCompletionContext(before string, hasColdBox, hasWheels bool) settingCompCtx {
	quoteIdx, _ := openStringQuoteOnLine(before)
	if quoteIdx < 0 {
		return settingCompCtx{}
	}

	prefix := before[quoteIdx+1:]
	if strings.ContainsRune(prefix, '#') {
		return settingCompCtx{}
	}

	openParen := findUnclosedParen(before[:quoteIdx])
	if openParen < 0 {
		return settingCompCtx{}
	}

	fnName, isMember := identBeforeParen(before[:openParen])
	if fnName == "" {
		return settingCompCtx{}
	}

	argIdx, namedArg := currentCallArgSlot(before[openParen+1 : quoteIdx])

	switch strings.ToLower(fnName) {
	case "getsetting":
		if !hasColdBox {
			return settingCompCtx{}
		}

		if namedArg != "" {
			if !strings.EqualFold(namedArg, "name") {
				return settingCompCtx{}
			}
		} else if argIdx != 0 {
			return settingCompCtx{}
		}

		return settingCompCtx{
			mode:      settingCompColdBoxApp,
			prefix:    prefix,
			editStart: quoteIdx + 1,
		}

	case "getmodulesettings", "getmoduleconfig":
		if !hasColdBox {
			return settingCompCtx{}
		}

		if module := moduleOfSettingArg(fnName, before[openParen+1:quoteIdx], argIdx, namedArg); module != "" {
			return settingCompCtx{
				mode:      settingCompColdBoxModuleKey,
				module:    module,
				prefix:    prefix,
				editStart: quoteIdx + 1,
			}
		}

		if namedArg != "" {
			if !strings.EqualFold(namedArg, "module") && !strings.EqualFold(namedArg, "name") {
				return settingCompCtx{}
			}
		} else if argIdx != 0 {
			return settingCompCtx{}
		}

		return settingCompCtx{
			mode:      settingCompColdBoxModule,
			prefix:    prefix,
			editStart: quoteIdx + 1,
		}

	case "get":
		if !hasWheels || isMember {
			return settingCompCtx{}
		}

		if namedArg != "" {
			if !strings.EqualFold(namedArg, "name") {
				return settingCompCtx{}
			}
		} else if argIdx != 0 {
			return settingCompCtx{}
		}

		return settingCompCtx{
			mode:      settingCompWheels,
			prefix:    prefix,
			editStart: quoteIdx + 1,
		}
	}

	return settingCompCtx{}
}

func (s *Server) settingCompletionItems(file string, pos protocol.Position, content string, ctx settingCompCtx) []protocol.CompletionItem {
	idx := s.frameworkSettings(file)
	if idx == nil {
		return nil
	}

	lineText := routeLineAt(content, int(pos.Line))
	editRange := settingEditRange(pos, lineText, ctx.editStart)
	lowPrefix := strings.ToLower(ctx.prefix)

	switch ctx.mode {
	case settingCompColdBoxInjectDSL:
		return coldBoxInjectDSLItems(lowPrefix, editRange)

	case settingCompColdBoxApp:
		return s.settingDeclCompletionItems(idx.appOrder, idx.appSettings, lowPrefix, editRange)

	case settingCompColdBoxModule:
		return s.moduleCompletionItems(idx, lowPrefix, editRange)

	case settingCompColdBoxModuleKey:
		keys := idx.moduleKeysSorted(ctx.module)
		modMap := idx.moduleSettings[strings.ToLower(ctx.module)]

		return s.settingDeclCompletionItems(keys, modMap, lowPrefix, editRange)

	case settingCompWheels:
		return s.settingDeclCompletionItems(idx.wheelsOrder, idx.wheelsSettings, lowPrefix, editRange)

	case settingCompNone:
	}

	return nil
}

func coldBoxInjectDSLItems(lowPrefix string, editRange *protocol.Range) []protocol.CompletionItem {
	dsls := []struct {
		label  string
		detail string
	}{
		{"coldbox:setting:", "ColdBox application setting"},
		{"coldbox:moduleSettings:", "ColdBox module settings struct"},
		{"coldbox:moduleConfig:", "ColdBox module configuration"},
	}

	var items []protocol.CompletionItem

	for _, d := range dsls {
		if !strings.HasPrefix(strings.ToLower(d.label), lowPrefix) {
			continue
		}

		item := protocol.CompletionItem{
			Label:    d.label,
			Kind:     protocol.CompletionItemKindKeyword,
			Detail:   optStr(d.detail),
			SortText: optStr("0" + d.label),
		}
		if editRange != nil {
			item.TextEdit = &protocol.TextEdit{Range: *editRange, NewText: d.label}
		}

		items = append(items, item)
	}

	return items
}

func (s *Server) settingDeclCompletionItems(
	order []string,
	declsByKey map[string][]frameworkSettingDecl,
	lowPrefix string,
	editRange *protocol.Range,
) []protocol.CompletionItem {
	var items []protocol.CompletionItem

	for _, lowKey := range order {
		if !strings.HasPrefix(lowKey, lowPrefix) {
			continue
		}

		decls := declsByKey[lowKey]
		if len(decls) == 0 {
			continue
		}

		primary := decls[0]

		detail := primary.Value
		if detail == "" {
			detail = settingKindLabel(&primary)
		}

		item := protocol.CompletionItem{
			Label:         primary.Key,
			Kind:          protocol.CompletionItemKindProperty,
			Detail:        optStr(detail),
			Documentation: tooltip(s.formatSettingMarkdown(decls)),
			SortText:      optStr("0" + lowKey),
		}
		if editRange != nil {
			item.TextEdit = &protocol.TextEdit{Range: *editRange, NewText: primary.Key}
		}

		items = append(items, item)
	}

	return items
}

func (s *Server) moduleCompletionItems(idx *frameworkSettingsIndex, lowPrefix string, editRange *protocol.Range) []protocol.CompletionItem {
	var items []protocol.CompletionItem

	for _, lowMod := range idx.moduleOrder {
		if !strings.HasPrefix(lowMod, lowPrefix) {
			continue
		}

		mod := idx.modules[lowMod]

		detail := mod.Title
		if detail == "" {
			detail = "ColdBox module"
		}

		item := protocol.CompletionItem{
			Label:         mod.Name,
			Kind:          protocol.CompletionItemKindModule,
			Detail:        optStr(detail),
			Documentation: tooltip(s.formatModuleMarkdown(&mod, idx)),
			SortText:      optStr("0" + lowMod),
		}
		if editRange != nil {
			item.TextEdit = &protocol.TextEdit{Range: *editRange, NewText: mod.Name}
		}

		items = append(items, item)
	}

	return items
}

// moduleSettingDotCompletion handles dot completion after
// `getModuleSettings("cbauth").` or `<injectedModuleSettingsProp>.`.
func (s *Server) moduleSettingDotCompletion(file, content string, line, char int) []protocol.CompletionItem {
	if !s.hasFramework("coldbox") {
		return nil
	}

	lineText := routeLineAt(content, line)
	if char <= 0 || char > len(lineText) {
		return nil
	}

	before := lineText[:char]

	// Strip trailing partial identifier being typed after the dot.
	dotPos := len(before) - 1
	for dotPos >= 0 && lex.IsIdent(before[dotPos]) {
		dotPos--
	}

	if dotPos < 0 || before[dotPos] != '.' {
		return nil
	}

	receiver := strings.TrimSpace(before[:dotPos])

	module := moduleFromDotReceiver(content, receiver)
	if module == "" {
		return nil
	}

	idx := s.frameworkSettings(file)
	if idx == nil {
		return nil
	}

	keys := idx.moduleKeysSorted(module)
	if len(keys) == 0 {
		return nil
	}

	modMap := idx.moduleSettings[strings.ToLower(module)]

	var items []protocol.CompletionItem

	for _, lowKey := range keys {
		if strings.ContainsRune(lowKey, '.') {
			continue
		}

		decls := modMap[lowKey]
		if len(decls) == 0 {
			continue
		}

		primary := decls[0]

		detail := primary.Value
		if detail == "" {
			detail = fmt.Sprintf("module setting (%s)", module)
		}

		items = append(items, protocol.CompletionItem{
			Label:         primary.Key,
			Kind:          protocol.CompletionItemKindProperty,
			Detail:        optStr(detail),
			Documentation: tooltip(s.formatSettingMarkdown(decls)),
			SortText:      optStr("0" + lowKey),
		})
	}

	return items
}

func moduleFromDotReceiver(content, receiver string) string {
	// 1. Direct call: `getModuleSettings("cbauth")` or `controller.getModuleSettings("cbauth")`
	if mod := extractModuleSettingsCallArg(receiver); mod != "" {
		return mod
	}

	// 2. Property injected with `inject="coldbox:moduleSettings:cbauth"`
	varName := trailingIdentOfReceiver(receiver)
	if varName == "" {
		return ""
	}

	return findInjectedModuleSettingsVar(content, varName)
}

func extractModuleSettingsCallArg(receiver string) string {
	receiver = strings.TrimSpace(receiver)
	if !strings.HasSuffix(receiver, ")") {
		return ""
	}

	openParen := findMatchingOpenParen(receiver, len(receiver)-1)
	if openParen < 0 {
		return ""
	}

	fnName, _ := identBeforeParen(receiver[:openParen])
	if !strings.EqualFold(fnName, "getModuleSettings") {
		return ""
	}

	inner := strings.TrimSpace(receiver[openParen+1 : len(receiver)-1])

	return extractFirstStringArg(inner, "module", "name")
}

func trailingIdentOfReceiver(receiver string) string {
	receiver = strings.TrimRight(receiver, " \t")
	if receiver == "" {
		return ""
	}

	end := len(receiver)
	start := end

	for start > 0 && lex.IsIdent(receiver[start-1]) {
		start--
	}

	if start == end {
		return ""
	}

	ident := receiver[start:end]
	if !isSimpleIdent(ident) {
		return ""
	}

	// If preceded by a dot, allow only `variables.<ident>` or `this.<ident>` (not `foo.bar`).
	before := strings.TrimRight(receiver[:start], " \t")
	if strings.HasSuffix(before, ".") {
		beforeDot := strings.TrimRight(before[:len(before)-1], " \t")
		scopeEnd := len(beforeDot)
		scopeStart := scopeEnd

		for scopeStart > 0 && lex.IsIdent(beforeDot[scopeStart-1]) {
			scopeStart--
		}

		scope := beforeDot[scopeStart:scopeEnd]
		if !strings.EqualFold(scope, "variables") && !strings.EqualFold(scope, "this") {
			return ""
		}

		beforeScope := strings.TrimRight(beforeDot[:scopeStart], " \t")
		if strings.HasSuffix(beforeScope, ".") {
			return ""
		}
	}

	return ident
}

func findInjectedModuleSettingsVar(content, varName string) string {
	// Fast gate: skip scanning if the document never mentions moduleSettings.
	if parser.IndexFold(content, "box:modulesettings:") < 0 {
		return ""
	}

	sc := parser.NewSourceScanner(content)

	var toks []parser.Token

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			break
		}

		toks = append(toks, tok)
	}

	n := len(toks)
	for i := range n {
		if toks[i].Kind != parser.TokIdent {
			continue
		}

		if !strings.EqualFold(toks[i].Value, "property") && !strings.EqualFold(toks[i].Value, "cfproperty") {
			continue
		}

		name, inject := parsePropertyNameAndInject(toks, i+1)
		if !strings.EqualFold(name, varName) {
			continue
		}

		const pfx = "coldbox:modulesettings:"

		inject, _ = coldBoxDSL(inject)

		low := strings.ToLower(inject)
		if strings.HasPrefix(low, pfx) {
			mod := inject[len(pfx):]
			if colon := strings.IndexByte(mod, ':'); colon >= 0 {
				mod = mod[:colon]
			}

			return strings.TrimSpace(mod)
		}
	}

	return ""
}

func parsePropertyNameAndInject(toks []parser.Token, start int) (name, inject string) {
	n := len(toks)
	i := start

	// Shorthand: `property string foo inject="..."` or `property foo inject="..."`
	var bareIdents []string

	for i < n {
		k := toks[i].Kind
		if k == parser.TokSemicolon || k == parser.TokGT || k == parser.TokLBrace || k == parser.TokRBrace {
			break
		}

		// The next property, after one with no semicolon.
		if i > start && k == parser.TokIdent && strings.EqualFold(toks[i].Value, "property") && i+1 < n && toks[i+1].Kind == parser.TokIdent {
			break
		}

		if k == parser.TokIdent && i+2 < n && toks[i+1].Kind == parser.TokEquals {
			attr := toks[i].Value
			if val, ok := unquoteToken(toks[i+2]); ok {
				if strings.EqualFold(attr, "name") {
					name = val
				} else if strings.EqualFold(attr, "inject") {
					inject = val
				}
			}

			i += 3

			continue
		}

		if k == parser.TokIdent {
			bareIdents = append(bareIdents, toks[i].Value)
		}

		i++
	}

	if name == "" && len(bareIdents) > 0 {
		name = bareIdents[len(bareIdents)-1]
	}

	return name, inject
}

// ---------------------------------------------------------------------------
// Go-to-definition & Hover
// ---------------------------------------------------------------------------

func (s *Server) frameworkSettingTargetAt(content string, line, char int) settingTarget {
	hasColdBox := s.hasFramework("coldbox")
	hasWheels := s.hasFramework("wheels")

	if !hasColdBox && !hasWheels {
		return settingTarget{}
	}

	lineText := routeLineAt(content, line)
	if char < 0 || char > len(lineText) {
		return settingTarget{}
	}

	// 1. Inside a string literal on this line?
	if strStart, strEnd, val, ok := enclosingStringOnLine(lineText, char); ok {
		if hasColdBox {
			if t := coldBoxInjectTargetAt(lineText, strStart, val, char); t.kind != settingTargetNone {
				return t
			}
		}

		if t := settingCallTargetAt(lineText, strStart, strEnd, val, hasColdBox, hasWheels); t.kind != settingTargetNone {
			return t
		}
	}

	// 2. Member access on `getModuleSettings("mod").key` or `<injectedVar>.key`
	if hasColdBox {
		if t := moduleSettingMemberTargetAt(content, lineText, char); t.kind != settingTargetNone {
			return t
		}
	}

	return settingTarget{}
}

func coldBoxInjectTargetAt(lineText string, strStart int, val string, char int) settingTarget {
	if !strings.EqualFold(attrNameBeforeQuote(lineText[:strStart]), "inject") {
		return settingTarget{}
	}

	val, alias := coldBoxDSL(val)
	low := strings.ToLower(val)
	relChar := char - (strStart + 1) + alias

	const settingPrefix = "coldbox:setting:"
	if strings.HasPrefix(low, settingPrefix) {
		rest := val[len(settingPrefix):]
		if rest == "" {
			return settingTarget{}
		}

		if at := strings.LastIndexByte(rest, '@'); at > 0 && at+1 < len(rest) {
			key := rest[:at]
			mod := rest[at+1:]
			atPos := len(settingPrefix) + at

			if relChar > atPos {
				return settingTarget{kind: settingTargetColdBoxModule, module: mod}
			}

			return settingTarget{kind: settingTargetColdBoxModuleKey, module: mod, key: key}
		}

		return settingTarget{kind: settingTargetColdBoxApp, key: rest}
	}

	for _, pfx := range []string{"coldbox:modulesettings:", "coldbox:moduleconfig:"} {
		if strings.HasPrefix(low, pfx) {
			rest := val[len(pfx):]
			if rest == "" {
				return settingTarget{}
			}

			if colon := strings.IndexByte(rest, ':'); colon > 0 && colon+1 < len(rest) {
				mod := rest[:colon]
				key := rest[colon+1:]
				colonPos := len(pfx) + colon

				if relChar <= colonPos {
					return settingTarget{kind: settingTargetColdBoxModule, module: mod}
				}

				return settingTarget{kind: settingTargetColdBoxModuleKey, module: mod, key: key}
			}

			return settingTarget{kind: settingTargetColdBoxModule, module: rest}
		}
	}

	return settingTarget{}
}

func settingCallTargetAt(lineText string, strStart, _ int, val string, hasColdBox, hasWheels bool) settingTarget {
	if val == "" || strings.ContainsRune(val, '#') {
		return settingTarget{}
	}

	openParen := findUnclosedParen(lineText[:strStart])
	if openParen < 0 {
		return settingTarget{}
	}

	fnName, isMember := identBeforeParen(lineText[:openParen])
	if fnName == "" {
		return settingTarget{}
	}

	argIdx, namedArg := currentCallArgSlot(lineText[openParen+1 : strStart])

	switch strings.ToLower(fnName) {
	case "getsetting":
		if !hasColdBox {
			return settingTarget{}
		}

		if (namedArg != "" && strings.EqualFold(namedArg, "name")) || (namedArg == "" && argIdx == 0) {
			return settingTarget{kind: settingTargetColdBoxApp, key: val}
		}

	case "getmodulesettings", "getmoduleconfig":
		if !hasColdBox {
			return settingTarget{}
		}

		if module := moduleOfSettingArg(fnName, lineText[openParen+1:strStart], argIdx, namedArg); module != "" {
			return settingTarget{kind: settingTargetColdBoxModuleKey, module: module, key: val}
		}

		if (namedArg != "" && (strings.EqualFold(namedArg, "module") || strings.EqualFold(namedArg, "name"))) || (namedArg == "" && argIdx == 0) {
			return settingTarget{kind: settingTargetColdBoxModule, module: val}
		}

	case "get":
		if !hasWheels || isMember {
			return settingTarget{}
		}

		if (namedArg != "" && strings.EqualFold(namedArg, "name")) || (namedArg == "" && argIdx == 0) {
			return settingTarget{kind: settingTargetWheels, key: val}
		}
	}

	return settingTarget{}
}

func moduleSettingMemberTargetAt(content, lineText string, char int) settingTarget {
	wordStart, wordEnd := identSpanAt(lineText, char)
	if wordStart < 0 || wordEnd <= wordStart {
		return settingTarget{}
	}

	if wordStart == 0 || lineText[wordStart-1] != '.' {
		return settingTarget{}
	}

	key := lineText[wordStart:wordEnd]
	receiver := strings.TrimSpace(lineText[:wordStart-1])

	module := moduleFromDotReceiver(content, receiver)
	if module == "" {
		return settingTarget{}
	}

	return settingTarget{
		kind:   settingTargetColdBoxModuleKey,
		module: module,
		key:    key,
	}
}

func (s *Server) resolveSettingTarget(file string, t settingTarget) (decls []frameworkSettingDecl, mod *frameworkModuleDecl) {
	idx := s.frameworkSettings(file)
	if idx == nil {
		return nil, nil
	}

	switch t.kind {
	case settingTargetColdBoxApp:
		return idx.appSettings[strings.ToLower(t.key)], nil
	case settingTargetColdBoxModule:
		if m, ok := idx.modules[strings.ToLower(t.module)]; ok {
			return nil, &m
		}
	case settingTargetColdBoxModuleKey:
		if modMap := idx.moduleSettings[strings.ToLower(t.module)]; modMap != nil {
			return modMap[strings.ToLower(t.key)], nil
		}
	case settingTargetWheels:
		return idx.wheelsSettings[strings.ToLower(t.key)], nil
	case settingTargetNone:
	}

	return nil, nil
}

func (s *Server) frameworkSettingDefinitionStage(file, content string, line, char int) (any, bool) {
	target := s.frameworkSettingTargetAt(content, line, char)
	if target.kind == settingTargetNone {
		return nil, false
	}

	decls, mod := s.resolveSettingTarget(file, target)
	if mod != nil && mod.File != "" {
		return s.settingDeclLocation(mod.File, mod.Line, mod.Col, mod.EndCol), true
	}

	if len(decls) == 0 {
		return nil, false
	}

	locs := make([]protocol.Location, 0, len(decls))
	for i := range decls {
		d := &decls[i]
		locs = append(locs, s.settingDeclLocation(d.File, d.Line, d.Col, d.EndCol))
	}

	if len(locs) == 1 {
		return locs[0], true
	}

	return locs, true
}

func (s *Server) settingDeclLocation(file string, line, col, endCol int) protocol.Location {
	u := fileuri.To(file)
	startChar := conv.Uint32(max(col, 0))
	endChar := conv.Uint32(max(endCol, col))

	if src, ok := s.readSettingsSource(file); ok {
		lineText := routeLineAt(src, line)
		if col >= 0 && col <= len(lineText) {
			startChar = conv.Uint32(lex.UTF16Len(lineText[:col]))
		}

		if endCol >= 0 && endCol <= len(lineText) {
			endChar = conv.Uint32(lex.UTF16Len(lineText[:endCol]))
		}
	}

	return protocol.Location{
		URI: u,
		Range: protocol.Range{
			Start: protocol.Position{Line: conv.Uint32(max(line, 0)), Character: startChar},
			End:   protocol.Position{Line: conv.Uint32(max(line, 0)), Character: endChar},
		},
	}
}

func (s *Server) frameworkSettingHover(file, content string, line, char int) *protocol.Hover {
	target := s.frameworkSettingTargetAt(content, line, char)
	if target.kind == settingTargetNone {
		return nil
	}

	decls, mod := s.resolveSettingTarget(file, target)

	var md string

	switch {
	case mod != nil:
		md = s.formatModuleMarkdown(mod, s.frameworkSettings(file))
	case len(decls) > 0:
		md = s.formatSettingMarkdown(decls)
	default:
		return nil
	}

	return &protocol.Hover{
		Contents: &protocol.MarkupContent{
			Kind:  protocol.MarkupKindMarkdown,
			Value: md,
		},
	}
}

func (s *Server) formatSettingMarkdown(decls []frameworkSettingDecl) string {
	if len(decls) == 0 {
		return ""
	}

	primary := &decls[0]

	var b strings.Builder

	fmt.Fprintf(&b, "**%s** `%s`", settingKindLabel(primary), primary.Key)

	if primary.Value != "" {
		fmt.Fprintf(&b, "\n\n```cfs\n%s\n```", primary.Value)
	}

	if primary.Component != "" {
		fmt.Fprintf(&b, "\n\nComponent: `%s`", primary.Component)
	}

	fmt.Fprintf(&b, "\n\nDeclared in `%s:%d`", s.relativeSettingPath(primary.File), primary.Line+1)

	if primary.Env != "" {
		fmt.Fprintf(&b, " (environment `%s`)", primary.Env)
	}

	if len(decls) > 1 {
		b.WriteString("\n\n**Overrides:**")

		for i := 1; i < len(decls); i++ {
			d := &decls[i]

			env := d.Env
			if env == "" {
				env = "override"
				// The module's own value, which the application's replaces.
				if strings.EqualFold(filepath.Base(d.File), "ModuleConfig.cfc") {
					env = "module default"
				}
			}

			val := d.Value
			if val == "" {
				val = "(dynamic)"
			}

			fmt.Fprintf(&b, "\n- `%s`: `%s` (`%s:%d`)", env, val, s.relativeSettingPath(d.File), d.Line+1)
		}
	}

	return b.String()
}

func (s *Server) formatModuleMarkdown(mod *frameworkModuleDecl, idx *frameworkSettingsIndex) string {
	var b strings.Builder

	fmt.Fprintf(&b, "**ColdBox module** `%s`", mod.Name)

	if mod.Title != "" {
		fmt.Fprintf(&b, " — %s", mod.Title)
	}

	if mod.File != "" {
		fmt.Fprintf(&b, "\n\nDeclared in `%s:%d`", s.relativeSettingPath(mod.File), mod.Line+1)
	}

	if idx != nil {
		keys := idx.moduleKeysSorted(mod.Name)
		if len(keys) > 0 {
			b.WriteString("\n\n**Settings:** ")

			limit := min(len(keys), 10)
			names := make([]string, 0, limit)
			modMap := idx.moduleSettings[strings.ToLower(mod.Name)]

			for _, k := range keys[:limit] {
				if ds := modMap[k]; len(ds) > 0 {
					names = append(names, "`"+ds[0].Key+"`")
				}
			}

			b.WriteString(strings.Join(names, ", "))

			if len(keys) > limit {
				fmt.Fprintf(&b, " (+%d more)", len(keys)-limit)
			}
		}
	}

	return b.String()
}

func settingKindLabel(d *frameworkSettingDecl) string {
	switch d.Kind {
	case settingKindColdBoxConfig:
		return "ColdBox config setting"
	case settingKindColdBoxModule:
		return fmt.Sprintf("ColdBox module setting (%s)", d.Module)
	case settingKindWheels:
		return "Wheels setting"
	default:
		return "ColdBox setting"
	}
}

func (s *Server) relativeSettingPath(absPath string) string {
	for _, root := range s.searchRoots() {
		if rel, err := filepath.Rel(root, absPath); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}

	return filepath.ToSlash(absPath)
}

// ---------------------------------------------------------------------------
// Line-level cursor scanning helpers
// ---------------------------------------------------------------------------

func settingEditRange(pos protocol.Position, lineText string, editStart int) *protocol.Range {
	if editStart < 0 || editStart > len(lineText) {
		return nil
	}

	startCol := conv.Uint32(lex.UTF16Len(lineText[:editStart]))

	return &protocol.Range{
		Start: protocol.Position{Line: pos.Line, Character: startCol},
		End:   pos,
	}
}

func openStringQuoteOnLine(before string) (int, byte) {
	var quote byte

	openIdx := -1

	for i := 0; i < len(before); i++ {
		ch := before[i]
		if quote == 0 {
			if ch == '"' || ch == '\'' {
				quote = ch
				openIdx = i
			}

			continue
		}

		if ch == quote {
			if i+1 < len(before) && before[i+1] == quote {
				i++

				continue
			}

			quote = 0
			openIdx = -1
		}
	}

	return openIdx, quote
}

func enclosingStringOnLine(lineText string, char int) (start, end int, val string, ok bool) {
	var quote byte

	openIdx := -1

	for i := 0; i < len(lineText); i++ {
		ch := lineText[i]
		if quote == 0 {
			if ch == '"' || ch == '\'' {
				quote = ch
				openIdx = i
			}

			continue
		}

		if ch == quote {
			if i+1 < len(lineText) && lineText[i+1] == quote {
				i++

				continue
			}

			if char > openIdx && char <= i {
				raw := lineText[openIdx+1 : i]
				if quote == '"' {
					raw = strings.ReplaceAll(raw, `""`, `"`)
				} else {
					raw = strings.ReplaceAll(raw, `''`, `'`)
				}

				return openIdx, i, raw, true
			}

			quote = 0
			openIdx = -1
		}
	}

	return -1, -1, "", false
}

func attrNameBeforeQuote(beforeQuote string) string {
	s := strings.TrimRight(beforeQuote, " \t")
	if !strings.HasSuffix(s, "=") {
		return ""
	}

	s = strings.TrimRight(s[:len(s)-1], " \t")
	end := len(s)
	start := end

	for start > 0 && lex.IsIdent(s[start-1]) {
		start--
	}

	return s[start:end]
}

func identBeforeParen(beforeParen string) (name string, isMember bool) {
	s := strings.TrimRight(beforeParen, " \t")
	end := len(s)
	start := end

	for start > 0 && lex.IsIdent(s[start-1]) {
		start--
	}

	if start == end {
		return "", false
	}

	name = s[start:end]
	prefix := strings.TrimRight(s[:start], " \t")
	isMember = strings.HasSuffix(prefix, ".")

	return name, isMember
}

func currentCallArgSlot(argPrefix string) (argIdx int, namedArg string) {
	depth := 0

	var quote byte

	lastComma := -1

	for i := 0; i < len(argPrefix); i++ {
		ch := argPrefix[i]
		if quote != 0 {
			if ch == quote {
				if i+1 < len(argPrefix) && argPrefix[i+1] == quote {
					i++

					continue
				}

				quote = 0
			}

			continue
		}

		switch ch {
		case '"', '\'':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				argIdx++
				lastComma = i
			}
		}
	}

	seg := strings.TrimSpace(argPrefix[lastComma+1:])
	if strings.HasSuffix(seg, "=") {
		cand := strings.TrimSpace(seg[:len(seg)-1])
		if isSimpleIdent(cand) {
			namedArg = cand
		}
	}

	return argIdx, namedArg
}

func findMatchingOpenParen(s string, closeIdx int) int {
	depth := 0

	var quote byte

	for i := closeIdx; i >= 0; i-- {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				if i > 0 && s[i-1] == quote {
					i--

					continue
				}

				quote = 0
			}

			continue
		}

		switch ch {
		case '"', '\'':
			quote = ch
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

func extractFirstStringArg(argsText string, allowedNamed ...string) string {
	s := strings.TrimSpace(argsText)
	if s == "" {
		return ""
	}

	// Optional named argument prefix: `module = "cbauth"`
	if eq := strings.IndexByte(s, '='); eq > 0 {
		lhs := strings.TrimSpace(s[:eq])
		if isSimpleIdent(lhs) {
			matched := false

			for _, a := range allowedNamed {
				if strings.EqualFold(lhs, a) {
					matched = true

					break
				}
			}

			if !matched {
				return ""
			}

			s = strings.TrimSpace(s[eq+1:])
		}
	}

	if len(s) < 2 || (s[0] != '"' && s[0] != '\'') {
		return ""
	}

	q := s[0]
	for i := 1; i < len(s); i++ {
		if s[i] == q {
			if i+1 < len(s) && s[i+1] == q {
				i++

				continue
			}

			return s[1:i]
		}
	}

	return ""
}

func identSpanAt(lineText string, char int) (start, end int) {
	if char < 0 || char > len(lineText) {
		return -1, -1
	}

	pos := char
	if pos == len(lineText) || !lex.IsIdent(lineText[pos]) {
		if pos > 0 && lex.IsIdent(lineText[pos-1]) {
			pos--
		} else {
			return -1, -1
		}
	}

	start = pos
	for start > 0 && lex.IsIdent(lineText[start-1]) {
		start--
	}

	end = pos + 1
	for end < len(lineText) && lex.IsIdent(lineText[end]) {
		end++
	}

	return start, end
}
