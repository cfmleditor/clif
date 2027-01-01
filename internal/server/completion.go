package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/abspath"
	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// Completion feature flags — set to false to disable specific providers.
const (
	CompletionBuiltinFunctions = true
	CompletionLocalVariables   = true
	CompletionDotMethods       = true
	CompletionMemberFunctions  = true
	CompletionTags             = true
	CompletionCloseTags        = true
	CompletionAttributes       = true
)

// Sort priority prefixes for completion items. Lower ASCII = higher priority.
// Each category has a unique prefix to ensure deliberate ordering.
const (
	SortCloseTags       = "0" // immediate actions (close tag, remove duplicate >)
	SortFuncArguments   = "1" // named function arguments (companyCode=)
	SortLocalVariables  = "2" // local/function-scoped variables
	SortUserFunctions   = "3" // user-defined functions and methods in current file
	SortProperties      = "4" // this/variables properties
	SortGlobalVariables = "5" // file-scope global variables
	SortTags            = "6" // CF and HTML tags
	SortScopes          = "7" // scope keywords (VARIABLES, ARGUMENTS, etc.)
	SortBuiltinFuncs    = "8" // built-in CFML functions
	SortMemberFuncs     = "9" // member functions (after dot on unresolved type)
)

// Cached global completion items (never change at runtime).
var (
	builtinFuncItems     []protocol.CompletionItem
	builtinFuncLabels    map[string]struct{}
	builtinFuncItemsOnce sync.Once
	memberFuncItems      []protocol.CompletionItem
	memberFuncItemsOnce  sync.Once
	// memberFuncEntries[i] is the docs entry memberFuncItems[i] came from,
	// which completionItem/resolve needs: see memberKey.
	memberFuncEntries []string
)

func getBuiltinFuncLabels() map[string]struct{} {
	_ = getBuiltinFuncItems()

	return builtinFuncLabels
}

func getBuiltinFuncItems() []protocol.CompletionItem {
	builtinFuncItemsOnce.Do(func() {
		fns := docs.AllFunctions()
		scopes := []string{
			"VARIABLES", "ARGUMENTS", "LOCAL", "THIS", "SERVER", "APPLICATION", "REQUEST", "SESSION",
			"FORM", "URL", "CGI", "COOKIE", "CLIENT", "ATTRIBUTES", "CALLER", "THISTAG",
		}
		builtinFuncItems = make([]protocol.CompletionItem, 0, len(fns)+len(scopes))
		builtinFuncLabels = make(map[string]struct{}, len(fns))

		for _, fn := range fns {
			var required []string

			for i := range fn.Params {
				if p := &fn.Params[i]; p.Required {
					required = append(required, p.Name)
				}
			}

			insertText := callSnippet(fn.Name, required)
			builtinFuncItems = append(builtinFuncItems, protocol.CompletionItem{
				Label:            fn.Name,
				Kind:             protocol.CompletionItemKindFunction,
				Detail:           optStr(fn.Syntax),
				Documentation:    tooltip(fn.Description),
				InsertText:       optStr(insertText),
				InsertTextFormat: protocol.InsertTextFormatSnippet,
				SortText:         optStr(SortBuiltinFuncs + fn.Name),
			})
			builtinFuncLabels[strings.ToLower(fn.Name)] = struct{}{}
		}

		for i, s := range scopes {
			builtinFuncItems = append(builtinFuncItems, protocol.CompletionItem{
				Label:    s,
				Kind:     protocol.CompletionItemKindKeyword,
				SortText: optStr(fmt.Sprintf("%s%02d%s", SortScopes, i, s)),
			})
		}
	})

	return builtinFuncItems
}

func getMemberFuncItems() []protocol.CompletionItem {
	memberFuncItemsOnce.Do(func() {
		mfs := docs.AllMemberFunctions()
		memberFuncItems = make([]protocol.CompletionItem, 0, len(mfs))
		memberFuncEntries = make([]string, 0, len(mfs))

		for _, mf := range mfs {
			memberFuncEntries = append(memberFuncEntries, mf.Entry.Name)
			memberFuncItems = append(memberFuncItems, protocol.CompletionItem{
				Label:         mf.Name,
				Kind:          protocol.CompletionItemKindMethod,
				Detail:        optStr(mf.Entry.Syntax),
				Documentation: tooltip(mf.Entry.Description),
				SortText:      optStr(SortMemberFuncs + mf.Name),
			})
		}
	})

	return memberFuncItems
}

// completionContext is what the cursor's position says about the request.
type completionContext struct {
	tagName     string
	triggerChar string
	char        int // the cursor as a byte column; params.Position stays in UTF-16
	dot         int // char without the member name being typed: just after the dot of `svc.sa`

	triggeredByTag, triggeredByClose, triggeredByDot bool
	closing, typingTag, inHashExpr, inAttrValue      bool
	inScriptRegion                                   bool // a string or a comment of script included
	inScriptCode                                     bool // in no string of it

	// comparing is a `<` or `>` just typed in script, `a >` or `() =>`, which
	// asks for nothing: a list opened there would take the Enter after it.
	comparing bool
}

// inScript says the cursor is in script and in no string (ParseResult.InScriptCode):
// a `<` there compares, however much what follows it looks like a tag.
func completionContextAt(params *protocol.CompletionParams, content string, hasDoc, inScript bool) completionContext {
	var c completionContext

	line := int(params.Position.Line)

	// The cursor as a byte column, which is what every helper below reads the
	// line with; params.Position stays the client's, in UTF-16 units, for the
	// edits that start at the cursor.
	if hasDoc {
		c.char = byteCol(content, line, params.Position.Character)

		c.dot = c.char
		for text := parser.LineTextAt(content, line); c.dot > 0 && c.dot <= len(text) && lex.IsIdent(text[c.dot-1]); {
			c.dot--
		}

		if !inScript {
			c.tagName = parser.FindEnclosingTag(content, line, c.char)
		}
	}

	if params.Context.TriggerCharacter != nil {
		c.triggerChar = *params.Context.TriggerCharacter
	}

	byChar := params.Context.TriggerKind == protocol.CompletionTriggerKindTriggerCharacter

	c.comparing = inScript && byChar && (c.triggerChar == "<" || c.triggerChar == ">")
	c.triggeredByTag = !inScript && ((byChar && c.triggerChar == "<") ||
		(hasDoc && strings.HasSuffix(parser.TextBeforeCursor(content, line, c.char), "<")))
	c.triggeredByClose = !inScript && byChar && c.triggerChar == ">"
	c.triggeredByDot = (byChar && c.triggerChar == ".") ||
		(hasDoc && (parser.WordBeforeDot(content, line, c.dot) != "" || afterClosingDot(content, line, c.dot)))

	if hasDoc && !inScript {
		c.closing = parser.IsClosingTagContext(content, line, c.char)
		if !c.closing && c.tagName == "" {
			c.typingTag = parser.IsTypingTagName(content, line, c.char)
		}

		c.inAttrValue = parser.IsInsideAttrValue(content, line, c.char)
	}

	if hasDoc {
		c.inHashExpr = parser.IsInsideHashExpr(content, line, c.char)
	}

	return c
}

// inScriptCode reports whether pos is in script and in no string, by the
// document's parse. The caller holds the document's lock.
func (s *Server) inScriptCode(docURI uri.URI, content string, pos protocol.Position) bool {
	pr := s.parseResultOf(docURI)
	line := int(pos.Line)

	return pr != nil && !isNewPage(docURI, content, pr) && pr.InScriptCode(content, line, byteCol(content, line, pos.Character))
}

// isNewPage reports whether a template is HTML with no CF tag, and no closing
// tag to tell it by, yet: the parse reads one as script.
func isNewPage(docURI uri.URI, content string, pr *parser.ParseResult) bool {
	if strings.EqualFold(filepath.Ext(string(docURI)), ".cfc") || parser.NewScanner(content).NextSkipComments().Kind != parser.TokLT {
		return false
	}

	regions := pr.RegionsOf(content)

	return len(regions) == 1 && regions[0].Kind == parser.RegionScript && len(regions[0].Text) == len(content)
}

func (s *Server) handleCompletion(_ context.Context, rawParams []byte) (any, error) {
	totalStart := time.Now()

	var params protocol.CompletionParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	defer s.lockDoc(params.TextDocument.URI)()

	content, hasDoc := s.getDocument(params.TextDocument.URI)

	t0 := time.Now()
	inScript := hasDoc && s.inScriptCode(params.TextDocument.URI, content, params.Position)
	cc := completionContextAt(&params, content, hasDoc, inScript)

	if pr := s.parseResultOf(params.TextDocument.URI); hasDoc && pr != nil && !isNewPage(params.TextDocument.URI, content, pr) {
		cc.inScriptRegion = pr.InScript(content, int(params.Position.Line), cc.char)
	}

	cc.inScriptCode = inScript

	contextDur := time.Since(t0)

	triggerKind := triggerKindName(params.Context.TriggerKind, cc.triggerChar)

	s.log.Debug("completion: request",
		cflog.String("trigger", triggerKind),
		cflog.Bool("triggeredByDot", cc.triggeredByDot),
		cflog.Bool("inHashExpr", cc.inHashExpr),
		cflog.Bool("inAttrValue", cc.inAttrValue),
		cflog.String("tagName", cc.tagName),
		cflog.Uint32("line", params.Position.Line),
		cflog.Uint32("char", params.Position.Character),
	)

	items, useSnippetDefault := s.completionItemsFor(&params, &cc, content, hasDoc)

	s.log.Debug("completion: total",
		cflog.Duration("context", contextDur),
		cflog.Duration("total", time.Since(totalStart)),
		cflog.Int("items", len(items)),
	)

	hoisted := useSnippetDefault && s.hoistCompletionSnippets()
	policy := snippetPolicy{tags: s.TagSnippets, functions: s.FunctionSnippets, plain: s.plainCompletions, hoisted: hoisted}

	if hasDoc {
		policy.beforeWritten(content, int(params.Position.Line), cc.char, cc.typingTag || cc.triggeredByTag)
	}

	items = policy.apply(items)

	if items == nil {
		items = []protocol.CompletionItem{}
	}

	list := &protocol.CompletionList{
		IsIncomplete: false,
		Items:        items,
	}
	if hoisted {
		list.Items = guardNonSnippetItems(list.Items)
		list.ItemDefaults = &protocol.CompletionItemDefaults{
			InsertTextFormat: protocol.InsertTextFormatSnippet,
		}
	}

	return list, nil
}

// triggerKindName is the trigger of a completion request as the debug log
// spells it.
func triggerKindName(kind protocol.CompletionTriggerKind, triggerChar string) string {
	switch kind {
	case protocol.CompletionTriggerKindInvoked:
		return "invoked"
	case protocol.CompletionTriggerKindTriggerCharacter:
		return "char:" + triggerChar
	case protocol.CompletionTriggerKindTriggerForIncompleteCompletions:
		return "incomplete"
	}

	return ""
}

// completionItemsFor is what the cursor's context offers, the first of these
// that applies: a doc block's tags, a hash expression's variables, an
// attribute value's values, the characters that close a tag, the attributes of
// the tag around the cursor, a tag name, the methods after a dot, and
// otherwise the named arguments of the call around the cursor and the
// document's cached variables and functions.
func (s *Server) completionItemsFor(params *protocol.CompletionParams, cc *completionContext, content string, hasDoc bool) ([]protocol.CompletionItem, bool) {
	char, tagName := cc.char, cc.tagName
	items := []protocol.CompletionItem(nil)
	useSnippetDefault := false

	docItems, inDocBlock := []protocol.CompletionItem(nil), false
	if hasDoc {
		docItems, inDocBlock = s.docBlockItems(content, params)
	}

	strCtx := s.completionStringContexts(content, params, cc, hasDoc, inDocBlock)

	switch {
	case inDocBlock:
		items = docItems
	case hasDoc && s.inProse(params, cc, content):
		// Every "." that ended a sentence of a comment or a page's text opened
		// a list of member functions.
		return nil, false
	case len(strCtx.named) > 0:
		return strCtx.named, false
	case strCtx.route.mode != routeCompNone:
		items = s.routeCompletionItems(params.Position, content, &strCtx.route)
	case strCtx.setting.mode != settingCompNone:
		items = s.settingCompletionItems(cfpath.FromURI(string(params.TextDocument.URI)), params.Position, content, strCtx.setting)
	case cc.comparing:
		return nil, false
	case cc.inHashExpr:
		if cc.triggeredByDot && hasDoc {
			return s.hashExprDotItems(params, cc, content), false
		}

		items = s.expressionItems(params, content, char)
		useSnippetDefault = true
	case len(strCtx.methods) > 0:
		return strCtx.methods, false
	case strCtx.comp.kind != componentPathNone:
		if strCtx.comp.kind != componentPathOther {
			items = s.componentPathItems(cfpath.FromURI(string(params.TextDocument.URI)), params.Position, content, strCtx.comp)
		}
	case strCtx.tmpl.ok:
		items = s.templatePathItems(params, content, strCtx.tmpl)
	case cc.inAttrValue && parser.IsInsideTagHash(content, int(params.Position.Line), char) && !cc.triggeredByDot:
		// `href="#url(` over several lines.
		items = s.expressionItems(params, content, char)
		useSnippetDefault = true
	case cc.inAttrValue:
		items, useSnippetDefault = s.attrValueCompletion(params, cc, content, hasDoc)
	case cc.triggeredByClose && hasDoc:
		if CompletionCloseTags {
			if item, ok := duplicateGtCompletion(content, int(params.Position.Line), char); ok {
				items = append(items, item)
			}

			if item, ok := closeTagCompletion(content, int(params.Position.Line), char); ok {
				items = append(items, item)
			}
		}
	// Before the tag cases: `<cfreturn svc.` is after a dot, not at an attribute.
	case cc.triggeredByDot && hasDoc:
		if modItems := s.moduleSettingDotCompletion(cfpath.FromURI(string(params.TextDocument.URI)), content, int(params.Position.Line), char); len(modItems) > 0 {
			items = modItems
		} else if CompletionDotMethods {
			t1 := time.Now()
			members := CompletionMemberFunctions && (!cc.inScriptRegion || cc.inScriptCode)

			if methods := s.codeDotMethods(params, cc, content, members); len(methods) > 0 {
				items = append(items, methods...)

				s.log.Debug("completion: dotMethods", cflog.Duration("dur", time.Since(t1)))
			} else if members {
				items = append(items, s.memberFuncItems()...)

				s.log.Debug("completion: memberFunctions", cflog.Duration("dur", time.Since(t1)))
			}
		}
	case cc.closing:
		if CompletionCloseTags {
			t1 := time.Now()
			items = s.closeTagItems(content, hasDoc, params.TextDocument.URI, params.Position, char)

			s.log.Debug("completion: closeTags", cflog.Duration("dur", time.Since(t1)))
		}
	case tagName != "" && !parser.IsSpecialTag(tagName):
		if CompletionAttributes {
			t1 := time.Now()
			items = tagAttributeItems(content, cursorOffset(content, int(params.Position.Line), char), tagName)

			s.log.Debug("completion: attributes", cflog.Duration("dur", time.Since(t1)))
		}
	case tagName == "cfelse":
		items = append(items, cfelseifItem(content, params.Position, char))
	case cc.triggeredByTag:
		if CompletionTags {
			t1 := time.Now()
			items = tagNameItems()

			s.log.Debug("completion: tags", cflog.Duration("dur", time.Since(t1)))
		}
	case cc.typingTag:
		if CompletionTags {
			items = tagNameItems()
		}
	default:
		if hasDoc {
			tagItems, values := s.scriptTagItems(params, cc, content)
			if values {
				return tagItems, false
			}

			if cc.inScriptRegion && !cc.inScriptCode {
				return s.scriptStringItems(params, cc, content), true
			}

			items = slices.Concat(tagItems, s.expressionItems(params, content, char))
		} else {
			items = s.completionFromCache(params.TextDocument.URI, int(params.Position.Line))
		}

		useSnippetDefault = true
	}

	return items, useSnippetDefault
}

// hashExprDotItems is what completes after a dot inside `#…#`: what can follow
// one, and no function that stands on its own.
func (s *Server) hashExprDotItems(params *protocol.CompletionParams, cc *completionContext, content string) []protocol.CompletionItem {
	line := int(params.Position.Line)
	if modItems := s.moduleSettingDotCompletion(cfpath.FromURI(string(params.TextDocument.URI)), content, line, cc.char); len(modItems) > 0 {
		return modItems
	}

	if CompletionDotMethods {
		items := s.dotCompletionMethods(content, params.TextDocument.URI, line, cc.dot, CompletionMemberFunctions)
		if len(items) == 0 && CompletionMemberFunctions {
			items = s.memberFuncItems()
		}

		return items
	}

	return s.queryColumnItems(params.TextDocument.URI, content, parser.WordBeforeDot(content, line, cc.dot), line, cc.dot)
}

// scopeArgumentsCompletion returns the declared arguments for the enclosing function.
func (s *Server) scopeArgumentsCompletion(docURI uri.URI, line int) []protocol.CompletionItem {
	scope, _ := s.funcScopeAt(docURI, line)
	if scope.Start < 0 {
		return nil
	}

	defs := s.index.FunctionsForFile(docURI)
	for _, d := range defs {
		if strings.EqualFold(d.Name, scope.Name) {
			items := make([]protocol.CompletionItem, 0, len(d.Arguments))

			for _ai := range d.Arguments {
				arg := &d.Arguments[_ai]

				detail := arg.Type
				if arg.Required {
					detail += " required"
				}

				items = append(items, protocol.CompletionItem{
					Label:  arg.Name,
					Kind:   protocol.CompletionItemKindVariable,
					Detail: optStr(strings.TrimSpace(detail)),

					SortText: optStr(SortProperties + arg.Name),
				})
			}

			return items
		}
	}

	return nil
}

// superCompletion returns the functions of the components the file extends.
func (s *Server) superCompletion(docURI uri.URI) []protocol.CompletionItem {
	return s.memberItemsOf(s.basesOf(docURI), memberItems{private: true})
}

// basesOf is the files of the components docURI extends, nearest first.
func (s *Server) basesOf(docURI uri.URI) []string {
	path := cfpath.FromURI(string(docURI))
	if !strings.EqualFold(filepath.Ext(path), ".cfc") {
		return nil
	}

	return s.getResolver().ExtendsChain(path)[1:]
}

// afterClosingDot reports whether char follows the dot of `f( x ).` or
// `items[ i ].`, on one line or two, or a dot that starts its line, where a
// chain goes on from the lines above: a name, or a call with a comment after it.
func afterClosingDot(content string, line, char int) bool {
	at := parser.PositionToOffset(content, line, 0) + char
	if at < 2 || at > len(content) || content[at-1] != '.' {
		return false
	}

	before := strings.TrimRight(content[:at-1], " \t")
	if strings.HasSuffix(before, "\n") {
		return strings.TrimSpace(before) != ""
	}

	return endsValue(before)
}

// dotCompletionMethods returns completion items for methods on a component
// instance variable. It extracts the word before the dot, looks up the
// component ref, resolves the CFC path, and returns its function defs. With
// values, a built-in value's member functions too.
func (s *Server) dotCompletionMethods(content string, docURI uri.URI, line, char int, values bool) []protocol.CompletionItem {
	// Extract variable name before the dot
	varName := parser.WordBeforeDot(content, line, char)

	// If no simple word, check for call expression before dot: e.g. getService("tours").
	if varName == "" {
		if afterClosingDot(content, line, char) {
			if items := s.receiverItems(content, docURI, line, char, memberItems{snippets: true, values: values}); len(items) > 0 {
				return items
			}
		}

		callExpr := callExprBeforeDot(parser.LineTextAt(content, line), char)
		if callExpr == "" {
			return nil
		}

		comp := s.cfResolverSet().Resolve(callExpr)
		if comp == "" {
			return nil
		}

		cfcPath := s.getResolver().ComponentPath(comp, filepath.Dir(fileuri.Path(docURI)))
		if cfcPath == "" {
			return nil
		}

		return s.memberItemsOf(s.getResolver().ExtendsChain(cfcPath), memberItems{snippets: true})
	}

	// Scope dot completion: VARIABLES., ARGUMENTS., LOCAL., THIS., SUPER.
	switch strings.ToUpper(varName) {
	case "VARIABLES":
		own := s.compCache.GetFunc(docURI, "__variables__")

		items := appendNewItems(slices.Clone(own), s.inheritedVariableItems(docURI))

		return appendNewItems(items, s.memberItemsOf(s.basesOf(docURI), memberItems{private: true, noThis: true}))
	case "THIS":
		own := s.compCache.GetFunc(docURI, "__this__")

		return appendNewItems(slices.Clone(own), s.memberItemsOf(s.basesOf(docURI), memberItems{private: true}))
	case "ARGUMENTS":
		return s.scopeArgumentsCompletion(docURI, line)
	case "LOCAL":
		return s.localScopeItems(docURI, line)
	case "SUPER":
		return s.superCompletion(docURI)
	}

	// A query the document declares offers its columns. (Before the ref: a
	// query is given a native type, which is a ref too.)
	if items := s.queryColumnItems(docURI, content, varName, line, char); len(items) > 0 {
		return items
	}

	if items := s.receiverItems(content, docURI, line, char, memberItems{values: values}); len(items) > 0 {
		return items
	}

	// Nothing says what it holds, but the document names keys of it. It may
	// be any other value, whose members are offered too.
	if values {
		if keys := s.structKeyItems(docURI, content, line, char); len(keys) > 0 {
			return appendNewItems(keys, s.memberFuncItems())
		}
	}

	// `application.svc.`, which nothing types, is not a variable svc.
	if !receiverIsVariable(content, line, char, varName) {
		return nil
	}

	// Look up component ref for this variable in the current file.
	ref := s.refAt(docURI, varName, conv.Uint32(line))

	var component string

	switch {
	case ref != nil:
		component = ref.Component
	case s.componentOfAt(docURI, varName, conv.Uint32(line)) != "":
		component = s.componentOfAt(docURI, varName, conv.Uint32(line))
	case s.cfResolverSet().Resolve(varName) != "":
		component = s.cfResolverSet().Resolve(varName)
	default:
		return nil
	}

	return s.componentMemberItems(component, docURI)
}

// receiverItems lists the members of what the expression before the dot at the
// cursor holds.
func (s *Server) receiverItems(content string, docURI uri.URI, line, char int, want memberItems) []protocol.CompletionItem {
	dot := parser.PositionToOffset(content, line, 0) + char - 1

	receiver := s.callsOf(docURI, content).receiverBefore(dot)
	if want.values && receiver.Value != "" {
		members := s.valueMemberItems(receiver.Value)
		if docs.IsStruct(receiver.Value) {
			members = appendNewItems(s.structKeyItems(docURI, content, line, char), members)
		}

		return members
	}

	var items []protocol.CompletionItem
	for _, file := range receiver.Files {
		items = appendNewItems(items, s.memberItemsOf(s.getResolver().ExtendsChain(file), want))
	}

	return items
}

// receiverIsVariable reports whether the name before the dot at the cursor is a
// variable, bare or in a scope of the component's own, and not another value's
// member.
func receiverIsVariable(content string, line, char int, name string) bool {
	text := parser.LineTextAt(content, line)

	at := char - 1 - len(name)
	if at < 1 || at > len(text) || text[at-1] != '.' {
		return true
	}

	switch strings.ToLower(parser.WordBeforeDot(content, line, at)) {
	case "variables", "local", "arguments", "this":
		return true
	default:
		return false
	}
}

// callExprBeforeDot returns the call expression that ends just before the dot
// at char-1 — `getService("tours")` in `getService("tours").` — or "" when
// the dot does not follow a closing paren.
func callExprBeforeDot(lineText string, char int) string {
	dotPos := char - 1
	if dotPos <= 0 || dotPos >= len(lineText) || lineText[dotPos] != '.' || lineText[dotPos-1] != ')' {
		return ""
	}

	// Find matching open paren
	depth := 0

	for i := dotPos - 1; i >= 0; i-- {
		switch lineText[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth != 0 {
				continue
			}

			// Find function name start
			fnStart := i - 1
			for fnStart >= 0 && parser.IsWordChar(lineText[fnStart]) {
				fnStart--
			}

			return lineText[fnStart+1 : dotPos]
		}
	}

	return ""
}

// componentMemberItems lists the this-scope properties and the methods of
// component, resolved relative to the requesting document.
func (s *Server) componentMemberItems(component string, docURI uri.URI) []protocol.CompletionItem {
	// Resolve the dot-path to a CFC file relative to the current file's directory
	baseDir := filepath.Dir(fileuri.Path(docURI))

	var cfcPath string

	if abspath.Rooted(component) {
		if _, err := s.FS.Stat(component); err == nil {
			cfcPath = component
		}
	}

	if cfcPath == "" {
		cfcPath = s.getResolver().ComponentPath(component, baseDir)
	}

	if cfcPath == "" {
		return nil
	}

	return s.memberItemsOf(s.getResolver().ExtendsChain(cfcPath), memberItems{})
}

// memberItems says which members memberItemsOf lists, and how.
type memberItems struct {
	snippets bool // a method is inserted as a call with its required arguments
	private  bool // with private methods: for a component's own and its bases'
	values   bool // of a built-in value too: an array's functions
	noThis   bool // without the this-scope properties: for the variables scope
}

// memberItemsOf lists the this-scope properties and the methods of the
// components in files, a component and those it extends: of two of one name,
// the first, which is the one a call reaches.
func (s *Server) memberItemsOf(files []string, want memberItems) []protocol.CompletionItem {
	var items []protocol.CompletionItem

	for _, file := range files {
		// From the index when it holds the file, else parsed now.
		defs := s.getResolver().EnsureIndexed(file)

		var found []protocol.CompletionItem

		thisVars := s.index.ThisVarsForFile(cfpath.ToURI(file))
		if want.noThis {
			thisVars = nil
		}

		for _, v := range thisVars {
			found = append(found, protocol.CompletionItem{
				Label:    v,
				Kind:     protocol.CompletionItemKindProperty,
				SortText: optStr(SortLocalVariables + v),
			})
		}

		for _, d := range defs {
			if d.Private && !want.private {
				continue
			}

			item := protocol.CompletionItem{
				Label:  d.Name,
				Kind:   protocol.CompletionItemKindMethod,
				Detail: optStr(signatureDetail(d.Name, d.Arguments)),

				SortText: optStr(SortUserFunctions + d.Name),
			}
			if want.snippets {
				item.InsertText = optStr(callSnippet(d.Name, requiredArgs(d.Arguments)))
				item.InsertTextFormat = protocol.InsertTextFormatSnippet
			}

			if doc := stubDocMarkup(d); doc != nil {
				item.Documentation = doc
			}

			found = append(found, item)
		}

		items = appendNewItems(items, found)
	}

	return items
}

// appendNewItems appends to items those of more with a label it has not.
func appendNewItems(items, more []protocol.CompletionItem) []protocol.CompletionItem {
	if len(items) == 0 {
		return more
	}

	have := make(map[string]bool, len(items))
	for i := range items {
		have[strings.ToLower(items[i].Label)] = true
	}

	for i := range more {
		if !have[strings.ToLower(more[i].Label)] {
			items = append(items, more[i])
		}
	}

	return items
}

// signatureDetail renders `name(type arg, arg)` for a completion item.
func signatureDetail(name string, args []parser.Argument) string {
	var detail strings.Builder
	detail.WriteString(name)
	detail.WriteByte('(')

	for i := range args {
		arg := &args[i]
		if i > 0 {
			detail.WriteString(", ")
		}

		if arg.Type != "" {
			detail.WriteString(arg.Type)
			detail.WriteByte(' ')
		}

		detail.WriteString(arg.Name)
	}

	detail.WriteString(")")

	return detail.String()
}

// expressionItems is what an expression can hold at the cursor: the argument
// names of the call around it, then the document's cached names.
//
// Nothing may be appended to what it returns. The cached slice is handed over
// rather than copied when there is nothing to merge it with, so it can be the
// process-wide builtin list or a document's cache entry — either of which a
// later append could write into past its length, where a concurrent request is
// appending too. The copy this avoids is around half the bytes of a completion
// round trip: 383KB against the 742KB the whole request and its marshalling
// cost.
func (s *Server) expressionItems(params *protocol.CompletionParams, content string, char int) []protocol.CompletionItem {
	docURI, line := params.TextDocument.URI, int(params.Position.Line)

	args := s.argumentCompletion(content, docURI, line, char)

	cached := s.completionFromCache(docURI, line)
	if len(args) == 0 {
		return cached
	}

	return append(args, cached...)
}

// argumentCompletion is the argument names of the call whose brackets, on this
// line or an earlier one, the cursor is in, where one can be written: not in an
// argument's value.
func (s *Server) argumentCompletion(content string, docURI uri.URI, line, char int) []protocol.CompletionItem {
	text := parser.LineTextAt(content, line)

	call := s.parseResultOf(docURI).SignatureCallAt(content, line, utf16Len(text[:min(char, len(text))]))
	if call.Name == "" || !call.StartsArgument {
		return nil
	}

	funcName, qualifier := call.Name, call.Qualifier

	// A call that is followed to its declaration, before a built-in of its name.
	called := s.calledAround(docURI, content, &call, line)
	if called.value != "" {
		return nil
	}

	def := called.def

	// Try builtin
	if e, ok := docs.LookupFunction(funcName); ok && def == nil && qualifier == "" {
		var items []protocol.CompletionItem

		for i := range e.Params {
			p := &e.Params[i]

			items = append(items, protocol.CompletionItem{
				Label:  p.Name + "=",
				Kind:   protocol.CompletionItemKindField,
				Detail: optStr(p.Type),

				InsertText: optStr(p.Name + "="),

				InsertTextFormat: protocol.InsertTextFormatPlainText,
				SortText:         optStr(SortFuncArguments + p.Name),
			})
		}

		return items
	}

	// Try qualified user function
	if def == nil && qualifier != "" {
		def = s.resolveUserFunc(qualifier, funcName, docURI, conv.Uint32(line))
	}
	// Try unqualified
	switch {
	case def != nil:
	case qualifier != "":
		def = s.functionByName(funcName, true, docURI)
	default:
		// Prefer current file, else the first match. This runs on every
		// keystroke inside an argument list, so it must not copy the name's
		// bucket to read one entry out of it.
		if match, _, total := s.index.LookupPreferred(funcName, docURI); total > 0 {
			def = match
		}
	}

	if def == nil || len(def.Arguments) == 0 {
		return nil
	}

	var items []protocol.CompletionItem

	for _ai := range def.Arguments {
		arg := &def.Arguments[_ai]
		items = append(items, protocol.CompletionItem{
			Label:  arg.Name + "=",
			Kind:   protocol.CompletionItemKindField,
			Detail: optStr(arg.Type),

			InsertText: optStr(arg.Name + "="),

			InsertTextFormat: protocol.InsertTextFormatPlainText,
			SortText:         optStr(SortFuncArguments + arg.Name),
		})
	}

	return items
}

// callSnippet is a call to name with a placeholder for each required
// argument, and the cursor inside the parentheses when there is none. Every
// argument used to get one, so completing writeDump filled in every optional
// argument it takes (intellilucee#47); signature help shows the optional
// ones as they are needed, and a tag's snippet has always held only its
// required attributes (buildTagSnippet).
func callSnippet(name string, required []string) string {
	if len(required) == 0 {
		return name + "($0)"
	}

	var b strings.Builder

	b.WriteString(name)
	b.WriteByte('(')

	for i, arg := range required {
		if i > 0 {
			b.WriteString(", ")
		}

		fmt.Fprintf(&b, "${%d:%s}", i+1, arg)
	}

	b.WriteByte(')')

	return b.String()
}

func requiredArgs(args []parser.Argument) []string {
	var out []string

	for _ai := range args {
		a := &args[_ai]
		if a.Required {
			out = append(out, a.Name)
		}
	}

	return out
}

// writeArgDetail writes the argument list a function's completion item shows
// as its detail, every argument included, and the closing parenthesis.
func writeArgDetail(detail *strings.Builder, args []parser.Argument) {
	for i := range args {
		arg := &args[i]
		if i > 0 {
			detail.WriteString(", ")
		}

		if arg.Type != "" {
			detail.WriteString(arg.Type)
			detail.WriteByte(' ')
		}

		detail.WriteString(arg.Name)
	}

	detail.WriteString(")")
}

// buildTagSnippet creates a snippet for a CF tag with required attributes as tab stops.
func buildTagSnippet(tag *docs.Entry) string {
	params := tag.Params

	var b strings.Builder

	b.WriteString(tag.Name)

	tabIdx := 1

	for i := range params {
		p := &params[i]

		if p.Required {
			fmt.Fprintf(&b, ` %s="${%d:%s}"`, p.Name, tabIdx, p.Name)

			tabIdx++
		}
	}

	b.WriteString(">")

	return b.String()
}

func (s *Server) scopePrefix(scope string) string {
	switch s.Formatting.ScopeCase {
	case "upper":
		return strings.ToUpper(scope)
	case "lower":
		return strings.ToLower(scope)
	default:
		return scope
	}
}

// appendScopedVars offers each name twice: spelled with its scope, and bare
// but inserting the scoped spelling.
func appendScopedVars(items []protocol.CompletionItem, names []string, prefix string, kind protocol.CompletionItemKind) []protocol.CompletionItem {
	for _, v := range names {
		scoped := prefix + "." + v
		items = append(items, protocol.CompletionItem{
			Label:    scoped,
			Kind:     kind,
			SortText: optStr(SortGlobalVariables + v),
		}, protocol.CompletionItem{
			Label:  v,
			Kind:   kind,
			Detail: optStr(scoped),

			InsertText: optStr(scoped),

			SortText: optStr(SortGlobalVariables + v),
		})
	}

	return items
}

// queryColumnItems are the completions after `name.` when name is a query the
// document declares (parser.QueryColumns), or one returned by a local or
// service method call whose body declares its query columns
// (parser.ReturnedQueryColumns).
//
// A query is a variable of the function that declares it, so only the function
// around the cursor is read: a variable of another function, or an argument,
// that shares the name is not it.
func (s *Server) queryColumnItems(docURI uri.URI, content, name string, line, char int) []protocol.CompletionItem {
	if memberOfAnother(content, line, char) {
		return nil
	}

	if owner := queryReceiverQualifier(content, line, char); owner != "" {
		name = owner + "." + name
	}

	spans := s.functionSpansOfDoc(docURI, content)
	if parser.MayDeclareQueryNamed(content, unscopedQueryName(name)) {
		if items := queryColumnItems(content, name, line, char, spans); len(items) > 0 {
			return items
		}
	}

	return s.returnedQueryColumnItems(docURI, content, name, line, char, spans)
}

func unscopedQueryName(name string) string {
	if _, rest, ok := strings.Cut(name, "."); ok {
		return rest
	}

	return name
}

// queryColumnItems is s.queryColumnItems for the function spans of content, nil
// when there are none: the whole text is then read.
func queryColumnItems(content, name string, line, char int, spans []parser.FunctionSpan) []protocol.CompletionItem {
	off := cursorOffset(content, line, char)
	scope := queryScopeForCursor(name, off, spans)

	cols, ok := parser.DeclaredQueryColumns(content, name, off, scope)
	if !ok {
		return nil
	}

	return queryColumnItemsFromCols(cols)
}

func queryScopeForCursor(name string, off int, spans []parser.FunctionSpan) *parser.QueryScope {
	// The innermost function around the cursor.
	var around *parser.FunctionSpan

	for i := range spans {
		if sp := &spans[i]; sp.Start <= off && off <= sp.End && (around == nil || sp.End-sp.Start < around.End-around.Start) {
			around = sp
		}
	}

	switch {
	case around != nil && strings.HasPrefix(name, "variables."):
		// The component (or page) can initialize variables outside this function.
		// Assignments in other functions do not run just because they occur first.
		scope := &parser.QueryScope{}

		for i := range spans {
			sp := &spans[i]
			if sp.Start > around.Start || sp.End < around.End {
				scope.Skip = append(scope.Skip, *sp)
			}
		}

		return scope
	case around != nil:
		return &parser.QueryScope{From: around.Start, To: around.End}
	case len(spans) > 0:
		// Outside every function: what the functions declare is theirs.
		return &parser.QueryScope{Skip: spans}
	default:
		return nil
	}
}

func (s *Server) returnedQueryColumnItems(docURI uri.URI, content, name string, line, char int, spans []parser.FunctionSpan) []protocol.CompletionItem {
	off := cursorOffset(content, line, char)
	scope := queryScopeForCursor(name, off, spans)

	recv, method, ok := parser.QuerySourceCall(content, name, off, scope)
	if !ok || method == "" {
		return nil
	}

	// Same-file / self call: check current document first, then its extends chain.
	if recv == "" || strings.EqualFold(recv, "this") || strings.EqualFold(recv, "variables") {
		if cols, found := parser.ReturnedQueryColumns(content, method); found {
			return queryColumnItemsFromCols(cols)
		}

		if fn := s.getResolver().LookupFuncWithExtends(fileuri.Path(docURI), method); fn != nil && fn.URI != "" {
			if cols, found := s.returnedQueryColumnsInFile(fn.URI, method); found {
				return queryColumnItemsFromCols(cols)
			}
		}

		return nil
	}

	// Receiver call: resolve receiver component, locate method (with extends),
	// and inspect its returned query columns.
	comp := s.componentOfAt(docURI, recv, conv.Uint32(line))
	if comp == "" {
		if ref := s.refAt(docURI, recv, conv.Uint32(line)); ref != nil {
			comp = ref.Component
		}
	}

	if comp == "" {
		comp = s.cfResolverSet().Resolve(recv)
	}

	if comp == "" {
		return nil
	}

	cfcPath := s.getResolver().ComponentPath(comp, filepath.Dir(fileuri.Path(docURI)))
	if cfcPath == "" {
		return nil
	}

	targetURI := cfpath.ToURI(cfcPath)
	if fn := s.getResolver().LookupFuncWithExtends(cfcPath, method); fn != nil && fn.URI != "" {
		targetURI = fn.URI
	}

	if cols, found := s.returnedQueryColumnsInFile(targetURI, method); found {
		return queryColumnItemsFromCols(cols)
	}

	return nil
}

func (s *Server) returnedQueryColumnsInFile(targetURI uri.URI, method string) ([]string, bool) {
	if text, ok := s.getDocument(targetURI); ok {
		return parser.ReturnedQueryColumns(text, method)
	}

	text, err := vfs.ReadString(s.FS, fileuri.Path(targetURI))
	if err != nil {
		return nil, false
	}

	return parser.ReturnedQueryColumns(text, method)
}

func queryColumnItemsFromCols(cols []string) []protocol.CompletionItem {
	items := make([]protocol.CompletionItem, 0, len(cols)+3)
	seen := map[string]bool{}

	add := func(label, detail string, kind protocol.CompletionItemKind, rank string) {
		if seen[strings.ToLower(label)] {
			return
		}

		seen[strings.ToLower(label)] = true

		items = append(items, protocol.CompletionItem{
			Label:    label,
			Kind:     kind,
			Detail:   protocol.NewOptional(detail),
			SortText: protocol.NewOptional(rank + label),
		})
	}

	for _, c := range cols {
		add(c, "query column", protocol.CompletionItemKindField, "0")
	}

	add("recordCount", "query property", protocol.CompletionItemKindProperty, "1")
	add("currentRow", "query property", protocol.CompletionItemKindProperty, "1")
	add("columnList", "query property", protocol.CompletionItemKindProperty, "1")

	return items
}

// memberOfAnother reports whether the word before the dot at char-1 of the line
// is a member of another object, `cfg.users.`: it is not the variable of that
// name. A `local.` or `variables.` before it is the variable's own scope.
func memberOfAnother(content string, line, char int) bool {
	owner := queryReceiverQualifier(content, line, char)

	return owner != "" && owner != "local" && owner != "variables"
}

func queryReceiverQualifier(content string, line, char int) string {
	name := parser.WordBeforeDot(content, line, char)
	if name == "" {
		return ""
	}

	// The dot before the word, and the word before that dot.
	text := parser.LineTextAt(content, line)

	dot := char - 2 - len(name) // the dot after the word is at char-1, the word before it
	if dot < 0 || dot >= len(text) || text[dot] != '.' {
		return ""
	}

	owner := strings.ToLower(parser.WordBeforeDot(content, line, dot+1))
	if owner != "" {
		ownerStart := dot - len(owner)
		if ownerStart == 0 || text[ownerStart-1] != '.' {
			return owner
		}
	}

	return "."
}

// isLoopTag reports whether name is a tag whose condition attribute is an
// expression.
func isLoopTag(name string) bool {
	return strings.EqualFold(name, "cfloop") || strings.EqualFold(name, "cfwhile")
}

// attrValueCompletion is what completes in an attribute's value, or in a string
// of a tag's expression, and whether functions are among it.
func (s *Server) attrValueCompletion(params *protocol.CompletionParams, cc *completionContext, content string, hasDoc bool) ([]protocol.CompletionItem, bool) {
	line := int(params.Position.Line)

	// A `<` in script can read as a tag that the rest is an attribute of.
	if cc.triggeredByDot && hasDoc && CompletionDotMethods {
		if items := s.dotCompletionMethods(content, params.TextDocument.URI, line, cc.dot, false); len(items) > 0 {
			return items, false
		}
	}

	// A loop's condition is an expression, hashes or none.
	if !cc.triggeredByDot && isLoopTag(cc.tagName) && strings.EqualFold(parser.FindCurrentAttr(content, line, cc.char), "condition") {
		return s.expressionItems(params, content, cc.char), true
	}

	var items []protocol.CompletionItem
	if CompletionAttributes {
		items = attrValueItems(content, line, cc.char, cc.tagName)
	}

	if !cc.triggeredByDot && s.inExpressionArgument(params, content) {
		return s.expressionItems(params, content, cc.char), true
	}

	// No function: the value is text but for its `#…#`, align="left".
	return items, false
}

// expressionArguments are the functions that run a string they are given.
var expressionArguments = []string{"evaluate", "precisionEvaluate", "iif"}

// inExpressionArgument reports whether the string the cursor is in is given to
// a function that runs it: evaluate( "len( x )" ).
func (s *Server) inExpressionArgument(params *protocol.CompletionParams, content string) bool {
	call := s.parseResultOf(params.TextDocument.URI).SignatureCallAt(content, int(params.Position.Line), params.Position.Character)

	return call.Qualifier == "" && slices.ContainsFunc(expressionArguments, func(name string) bool { return strings.EqualFold(name, call.Name) })
}

// scriptStringItems is what completes in a string of script. It is text, so a
// function would be no call of it; a variable can be named in one, as
// isDefined( "total" ) does. A loop's condition and what evaluate() is given
// are expressions.
func (s *Server) scriptStringItems(params *protocol.CompletionParams, cc *completionContext, content string) []protocol.CompletionItem {
	items := s.expressionItems(params, content, cc.char)

	if s.stringRuns(params, cc, content) {
		return items
	}

	return slices.DeleteFunc(slices.Clone(items), func(item protocol.CompletionItem) bool {
		return item.Kind != protocol.CompletionItemKindVariable && item.Kind != protocol.CompletionItemKindKeyword
	})
}

// codeDotMethods is dotCompletionMethods at the cursor, without the methods in
// a string of script that is text, which calls none of them.
func (s *Server) codeDotMethods(params *protocol.CompletionParams, cc *completionContext, content string, members bool) []protocol.CompletionItem {
	items := s.dotCompletionMethods(content, params.TextDocument.URI, int(params.Position.Line), cc.dot, members)
	if !cc.inScriptRegion || cc.inScriptCode || s.stringRuns(params, cc, content) {
		return items
	}

	return slices.DeleteFunc(slices.Clone(items), func(item protocol.CompletionItem) bool {
		return item.Kind == protocol.CompletionItemKindMethod
	})
}

// stringRuns reports whether the string of script the cursor is in is code
// there: in a `#…#` of it, in what evaluate() is given, or as a loop's
// condition.
func (s *Server) stringRuns(params *protocol.CompletionParams, cc *completionContext, content string) bool {
	pr := s.parseResultOf(params.TextDocument.URI)
	if pr.InStringHash(content, int(params.Position.Line), cc.char) || s.inExpressionArgument(params, content) {
		return true
	}

	tag, ok := parser.ScriptTagAttrAt(pr.RegionsOf(content), cursorOffset(content, int(params.Position.Line), cc.char))

	return ok && strings.EqualFold(tag.Value, "condition") && isLoopTag("cf"+strings.TrimPrefix(strings.ToLower(tag.Tag), "cf"))
}
