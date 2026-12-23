package lint

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

func init() {
	registerSecurityCSRFRules(DefaultRegistry)
}

func registerSecurityCSRFRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "CSRF_MISSING_TOKEN",
		DefaultSeverity: "WARNING",
		Check:           checkCSRFMissingToken,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "CSRF_MISSING_FORM_TOKEN",
		DefaultSeverity: "INFO",
		Check:           checkCSRFMissingFormToken,
		OptIn:           true,
	})
}

// ---------------------------------------------------------------------------
// Configuration & global protection helpers
// ---------------------------------------------------------------------------

func csrfGlobalProtectionConfigured(fc *FileContext) bool {
	if fc.RC == nil {
		return false
	}

	for _, key := range []string{"CSRFChecker.globalProtection", "CSRF_MISSING_TOKEN.globalProtection"} {
		if strings.EqualFold(strings.TrimSpace(fc.RC.ParamString(key)), "true") {
			return true
		}
	}

	return false
}

func csrfCustomVerifiers(fc *FileContext) []string {
	if fc.RC == nil {
		return nil
	}

	out := fc.RC.ParamList("CSRFChecker.verifiers")
	if len(out) == 0 {
		out = fc.RC.ParamList("CSRF_MISSING_TOKEN.verifiers")
	}

	return out
}

func csrfCustomFormHelpers(fc *FileContext) []string {
	if fc.RC == nil {
		return nil
	}

	out := fc.RC.ParamList("CSRFChecker.formHelpers")
	if len(out) == 0 {
		out = fc.RC.ParamList("CSRF_MISSING_FORM_TOKEN.formHelpers")
	}

	return out
}

// hasAppGlobalCSRFProtection checks nearby framework configuration files for
// app-wide CSRF verification (cbcsrf enableAutoVerifier in config/ColdBox.cfc,
// or Wheels protectFromForgery() in a parent controllers/Controller.cfc).
func hasAppGlobalCSRFProtection(fc *FileContext) bool {
	if fc.Path == "" {
		return false
	}

	dir := filepath.Dir(fc.Path)
	if !filepath.IsAbs(dir) {
		return false
	}

	cache := fc.csrfGlobalCache

	for range 8 {
		cbPath := filepath.Join(dir, "config", "ColdBox.cfc")
		if checkCSRFConfigFile(fc, cache, "cb", cbPath, hasCBCSRFAutoVerifier) {
			return true
		}

		parentCtrl := filepath.Join(dir, "Controller.cfc")
		if !strings.EqualFold(parentCtrl, fc.Path) && strings.EqualFold(filepath.Base(dir), "controllers") {
			if checkCSRFConfigFile(fc, cache, "wheels", parentCtrl, wheelsControllerProtectsAll) {
				return true
			}
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}

		dir = parent
	}

	return false
}

func checkCSRFConfigFile(fc *FileContext, cache *sync.Map, kind, path string, check func(string) bool) bool {
	key := kind + "\x00" + strings.ToLower(filepath.Clean(path))
	if cache != nil {
		if v, ok := cache.Load(key); ok {
			got, _ := v.(bool)

			return got
		}
	}

	var (
		data []byte
		err  error
	)

	if fc.Resolver != nil && fc.Resolver.FS != nil {
		data, err = fc.Resolver.FS.ReadFile(path)
	} else {
		data, err = vfs.ReadRegular(path)
	}

	got := err == nil && check(string(data))
	if cache != nil {
		cache.Store(key, got)
	}

	return got
}

func hasCBCSRFAutoVerifier(src string) bool {
	if parser.IndexFold(src, "enableautoverifier") < 0 {
		return false
	}

	sc := parser.NewSourceScanner(src)

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return false
		}

		if tok.Kind != parser.TokIdent || !strings.EqualFold(tok.Value, "enableAutoVerifier") {
			continue
		}

		op := sc.NextSkipComments()
		if op.Kind != parser.TokEquals && op.Kind != parser.TokColon {
			continue
		}

		val := sc.NextSkipComments()
		if val.Kind == parser.TokIdent && strings.EqualFold(val.Value, "true") {
			return true
		}
	}
}

// wheelsControllerProtectsAll reports whether a Wheels Controller.cfc calls
// protectFromForgery() without an only= restriction.
func wheelsControllerProtectsAll(src string) bool {
	if parser.IndexFold(src, "protectfromforgery") < 0 {
		return false
	}

	sc := parser.NewSourceScanner(src)

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return false
		}

		if tok.Kind != parser.TokIdent || !strings.EqualFold(tok.Value, "protectFromForgery") {
			continue
		}

		open := sc.NextSkipComments()
		if open.Kind != parser.TokLParen {
			continue
		}

		end := parser.ClosingParen(src, open.Offset)
		if end < open.Offset+1 || end > len(src) {
			continue
		}

		args := parseNamedStringArgs(src[open.Offset+1 : end])
		if _, restricted := args["only"]; !restricted {
			return true
		}
	}
}

// ---------------------------------------------------------------------------
// 1. CSRF_MISSING_TOKEN (OptIn, WARNING)
// ---------------------------------------------------------------------------

func checkCSRFMissingToken(fc *FileContext) []report.Issue {
	if csrfGlobalProtectionConfigured(fc) || hasAppGlobalCSRFProtection(fc) {
		return nil
	}

	verifiers := csrfCustomVerifiers(fc)

	if strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return checkCSRFCFC(fc, verifiers)
	}

	return checkCSRFCFM(fc, verifiers)
}

func checkCSRFCFC(fc *FileContext, customVerifiers []string) []report.Issue {
	text := fc.Text()
	if componentHasVerifyCSRF(fc, text) {
		return nil
	}

	pr := fc.ParseResult()
	if pr == nil {
		return nil
	}

	spans := pr.FunctionSpans()
	if len(spans) == 0 {
		return nil
	}

	spanByName := make(map[string]parser.FunctionSpan, len(spans))

	for i := range spans {
		spanByName[strings.ToLower(spans[i].Name)] = spans[i]
	}

	calls := fc.CodeCalls()

	// ColdBox preHandler verifying CSRF covers every action in the handler.
	if pre, ok := spanByName["prehandler"]; ok && hasCSRFVerifierInRange(calls, text, customVerifiers, pre.Start, pre.End) {
		return nil
	}

	allowedMutating := coldboxMutatingAllowedMethods(text)
	wheelsProtected, wheelsExcept := wheelsConfigForgeryProtection(spanByName, calls)
	wheelsMutating := wheelsVerifiesMutatingActions(spanByName, calls)

	var issues []report.Issue

	reported := make(map[int]bool)

	for i := range spans {
		span := &spans[i]
		lowerName := strings.ToLower(span.Name)

		if lowerName == "init" || lowerName == "config" || lowerName == "prehandler" || lowerName == "posthandler" {
			continue
		}

		entryKind := csrfEntryPointKind(span, lowerName, text, fc, allowedMutating, wheelsMutating)
		if entryKind == "" {
			continue
		}

		if wheelsProtected && !wheelsExcept[lowerName] {
			continue
		}

		if functionHasVerifyCSRF(fc, text, span) {
			continue
		}

		if hasCSRFVerifierInRange(calls, text, customVerifiers, span.Start, span.End) {
			continue
		}

		line, _ := fc.Pos1(span.Start)
		if reported[line] {
			continue
		}

		reported[line] = true

		msg := fmt.Sprintf("State-changing %s '%s' has no CSRF token verification in reach (e.g. csrfVerifyToken(), verifycsrf, protectFromForgery(), or configured verifier).", entryKind, span.Name)
		issues = append(issues, fc.IssueAt(span.Start, msg, span.Name))
	}

	return issues
}

func csrfEntryPointKind(
	span *parser.FunctionSpan,
	lowerName string,
	text string,
	fc *FileContext,
	allowedMutating map[string]bool,
	wheelsMutating wheelsMutatingSet,
) string {
	if allowedMutating[lowerName] {
		return "ColdBox handler action"
	}

	if wheelsMutating.matches(lowerName) && !strings.EqualFold(span.Access, "private") {
		return "Wheels controller action"
	}

	if strings.EqualFold(span.Access, "remote") {
		if rangeHasStateWrite(fc, text, span.Start, span.End) || !isReadOnlyFunctionName(lowerName) {
			return "remote function"
		}
	}

	return ""
}

func checkCSRFCFM(fc *FileContext, customVerifiers []string) []report.Issue {
	text := fc.Text()
	calls := fc.CodeCalls()

	if hasCSRFVerifierInRange(calls, text, customVerifiers, 0, len(text)) {
		return nil
	}

	if !cfmAcceptsPostOrForm(text, calls) {
		return nil
	}

	writeOff, ok := firstStateWriteOffset(fc, text, 0, len(text))
	if !ok {
		return nil
	}

	msg := "Template processes form/POST input and performs a state-changing write without CSRF token verification in reach (e.g. csrfVerifyToken() or configured verifier)."

	return []report.Issue{fc.IssueAt(writeOff, msg, "")}
}

// ---------------------------------------------------------------------------
// Verifier & annotation detection
// ---------------------------------------------------------------------------

var builtinCSRFVerifiers = map[string]bool{
	"csrfverifytoken":    true,
	"csrfverify":         true,
	"verifycsrftoken":    true,
	"verifycsrf":         true,
	"protectfromforgery": true,
}

func hasCSRFVerifierInRange(calls []CodeCall, text string, custom []string, start, end int) bool {
	for i := range calls {
		c := &calls[i]
		if c.Offset < start || c.Offset >= end {
			continue
		}

		if callMatchesCSRFVerifier(c, text, custom) {
			return true
		}
	}

	return false
}

func callMatchesCSRFVerifier(c *CodeCall, text string, custom []string) bool {
	lower := strings.ToLower(c.Name)
	if builtinCSRFVerifiers[lower] {
		return true
	}

	// cbcsrf.verify(...)
	if lower == "verify" && c.IsMember && receiverBeforeOffsetEndsWith(text, c.Offset, "cbcsrf.") {
		return true
	}

	for _, name := range custom {
		want := strings.ToLower(strings.TrimSpace(name))
		if want == "" {
			continue
		}

		if dot := strings.LastIndexByte(want, '.'); dot >= 0 {
			if lower == want[dot+1:] && c.IsMember && receiverBeforeOffsetEndsWith(text, c.Offset, want[:dot+1]) {
				return true
			}

			continue
		}

		if lower == want {
			return true
		}
	}

	return false
}

func receiverBeforeOffsetEndsWith(text string, offset int, suffix string) bool {
	if offset <= 0 || offset > len(text) {
		return false
	}

	prefix := strings.TrimRight(text[:offset], " \t\r\n")
	if len(prefix) < len(suffix) {
		return false
	}

	tail := strings.ToLower(prefix[len(prefix)-len(suffix):])
	if tail != suffix {
		return false
	}

	idx := len(prefix) - len(suffix)
	if idx > 0 && lex.IsIdent(prefix[idx-1]) {
		return false
	}

	return true
}

func componentHasVerifyCSRF(fc *FileContext, text string) bool {
	if parser.IndexFold(text, "verifycsrf") < 0 {
		return false
	}

	for _, tag := range fc.Tags("cfcomponent") {
		if hasVerifyCSRFAttr(tag.Attrs()) {
			return true
		}
	}

	sc := parser.NewSourceScanner(text)

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF || tok.Kind == parser.TokLBrace {
			return false
		}

		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "verifycsrf") {
			return !nextTokenIsFalse(sc)
		}
	}
}

func functionHasVerifyCSRF(fc *FileContext, text string, span *parser.FunctionSpan) bool {
	headerEnd := span.Body
	if headerEnd <= span.Start || headerEnd > len(text) {
		headerEnd = min(span.Start+512, len(text))
	}

	header := text[span.Start:headerEnd]
	if parser.IndexFold(header, "verifycsrf") < 0 {
		return false
	}

	if span.Kind == parser.FunctionTag {
		for _, tag := range fc.Tags("cffunction") {
			if tag.Start >= span.Start && tag.Start < headerEnd && hasVerifyCSRFAttr(tag.Attrs()) {
				return true
			}
		}

		return false
	}

	sc := parser.NewSourceScanner(header)

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF || tok.Kind == parser.TokLBrace {
			return false
		}

		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "verifycsrf") {
			return !nextTokenIsFalse(sc)
		}
	}
}

func hasVerifyCSRFAttr(attrs map[string]string) bool {
	for k, v := range attrs {
		if strings.EqualFold(k, "verifycsrf") {
			return !strings.EqualFold(strings.TrimSpace(v), "false")
		}
	}

	return false
}

func unquoteToken(raw string) string {
	if lit, ok := unquoteSimpleLiteral(raw); ok {
		return lit
	}

	return raw
}

func nextTokenIsFalse(sc *parser.Scanner) bool {
	tok := sc.NextSkipComments()
	if tok.Kind != parser.TokEquals {
		return false
	}

	val := sc.NextSkipComments()

	return strings.EqualFold(strings.TrimSpace(unquoteToken(val.Value)), "false")
}

// ---------------------------------------------------------------------------
// Framework entry-point extractors (ColdBox allowedMethods, Wheels verifies)
// ---------------------------------------------------------------------------

func coldboxMutatingAllowedMethods(text string) map[string]bool {
	if parser.IndexFold(text, "allowedmethods") < 0 {
		return nil
	}

	out := map[string]bool{}
	sc := parser.NewSourceScanner(text)

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return out
		}

		if tok.Kind != parser.TokIdent || !strings.EqualFold(tok.Value, "allowedMethods") {
			continue
		}

		next := sc.NextSkipComments()
		switch next.Kind {
		case parser.TokEquals:
			parseAllowedMethodsStruct(sc, out)
		case parser.TokDot:
			action := sc.NextSkipComments()
			if action.Kind == parser.TokIdent && sc.NextSkipComments().Kind == parser.TokEquals {
				val := sc.NextSkipComments()
				if val.Kind == parser.TokString && hasMutatingHTTPVerb(unquoteToken(val.Value)) {
					out[strings.ToLower(action.Value)] = true
				}
			}
		case parser.TokLBracket:
			action := sc.NextSkipComments()

			closeBr := sc.NextSkipComments()
			if action.Kind == parser.TokString && closeBr.Kind == parser.TokRBracket && sc.NextSkipComments().Kind == parser.TokEquals {
				val := sc.NextSkipComments()
				if val.Kind == parser.TokString && hasMutatingHTTPVerb(unquoteToken(val.Value)) {
					out[strings.ToLower(unquoteToken(action.Value))] = true
				}
			}
		default:
		}
	}
}

func parseAllowedMethodsStruct(sc *parser.Scanner, out map[string]bool) {
	open := sc.NextSkipComments()
	if open.Kind != parser.TokLBrace {
		return
	}

	for {
		keyTok := sc.NextSkipComments()
		if keyTok.Kind == parser.TokEOF || keyTok.Kind == parser.TokRBrace {
			return
		}

		if keyTok.Kind == parser.TokComma {
			continue
		}

		var action string

		switch keyTok.Kind {
		case parser.TokIdent:
			action = keyTok.Value
		case parser.TokString:
			action = unquoteToken(keyTok.Value)
		default:
			continue
		}

		sep := sc.NextSkipComments()
		if sep.Kind != parser.TokColon && sep.Kind != parser.TokEquals {
			continue
		}

		valTok := sc.NextSkipComments()
		if valTok.Kind == parser.TokString && hasMutatingHTTPVerb(unquoteToken(valTok.Value)) {
			out[strings.ToLower(strings.TrimSpace(action))] = true
		}
	}
}

func hasMutatingHTTPVerb(verbs string) bool {
	for part := range strings.SplitSeq(verbs, ",") {
		switch strings.ToUpper(strings.TrimSpace(part)) {
		case "POST", "PUT", "PATCH", "DELETE":
			return true
		}
	}

	return false
}

type wheelsMutatingSet struct {
	all    bool
	only   map[string]bool
	except map[string]bool
}

func (w wheelsMutatingSet) matches(lowerName string) bool {
	if w.only[lowerName] {
		return true
	}

	return w.all && !w.except[lowerName]
}

func wheelsConfigForgeryProtection(spans map[string]parser.FunctionSpan, calls []CodeCall) (protected bool, except map[string]bool) {
	cfg, ok := spans["config"]
	if !ok {
		return false, nil
	}

	for i := range calls {
		c := &calls[i]
		if c.Offset < cfg.Start || c.Offset >= cfg.End || !strings.EqualFold(c.Name, "protectFromForgery") {
			continue
		}

		args := parseNamedStringArgs(c.ArgsText)
		if only, restricted := args["only"]; restricted && strings.TrimSpace(only) != "" {
			continue
		}

		ex := map[string]bool{}

		for name := range strings.SplitSeq(args["except"], ",") {
			if n := strings.ToLower(strings.TrimSpace(name)); n != "" {
				ex[n] = true
			}
		}

		return true, ex
	}

	return false, nil
}

func wheelsVerifiesMutatingActions(spans map[string]parser.FunctionSpan, calls []CodeCall) wheelsMutatingSet {
	var set wheelsMutatingSet

	cfg, ok := spans["config"]
	if !ok {
		return set
	}

	for i := range calls {
		c := &calls[i]
		if c.Offset < cfg.Start || c.Offset >= cfg.End || !strings.EqualFold(c.Name, "verifies") {
			continue
		}

		args := parseNamedStringArgs(c.ArgsText)
		if !wheelsVerifiesHasMutatingVerb(args) {
			continue
		}

		if only := strings.TrimSpace(args["only"]); only != "" {
			if set.only == nil {
				set.only = map[string]bool{}
			}

			for name := range strings.SplitSeq(only, ",") {
				if n := strings.ToLower(strings.TrimSpace(name)); n != "" {
					set.only[n] = true
				}
			}

			continue
		}

		set.all = true
		if set.except == nil {
			set.except = map[string]bool{}
		}

		for name := range strings.SplitSeq(args["except"], ",") {
			if n := strings.ToLower(strings.TrimSpace(name)); n != "" {
				set.except[n] = true
			}
		}
	}

	return set
}

func wheelsVerifiesHasMutatingVerb(args map[string]string) bool {
	for _, verb := range []string{"post", "put", "patch", "delete"} {
		if strings.EqualFold(strings.TrimSpace(args[verb]), "true") {
			return true
		}
	}

	return false
}

// parseNamedStringArgs parses `key = "val"` / `key = true` pairs from a call's
// argument text using the shared source scanner.
func parseNamedStringArgs(argsText string) map[string]string {
	out := map[string]string{}
	sc := parser.NewSourceScanner(argsText)

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return out
		}

		if tok.Kind != parser.TokIdent {
			continue
		}

		eq := sc.NextSkipComments()
		if eq.Kind != parser.TokEquals && eq.Kind != parser.TokColon {
			continue
		}

		val := sc.NextSkipComments()
		switch val.Kind {
		case parser.TokString:
			out[strings.ToLower(tok.Value)] = unquoteToken(val.Value)
		case parser.TokIdent, parser.TokNumber:
			out[strings.ToLower(tok.Value)] = val.Value
		default:
		}
	}
}

// ---------------------------------------------------------------------------
// State-changing write & POST/form detection
// ---------------------------------------------------------------------------

var readOnlyMethodPrefixes = []string{
	"get", "list", "find", "search", "fetch", "load", "read",
	"is", "has", "can", "check", "count", "lookup", "validate",
	"ping", "health", "render", "show", "view", "index",
	"preview", "export", "download",
}

func isReadOnlyFunctionName(lower string) bool {
	for _, p := range readOnlyMethodPrefixes {
		if lower == p {
			return true
		}

		if strings.HasPrefix(lower, p) && len(lower) > len(p) {
			return true
		}
	}

	return false
}

var mutatingFileActions = map[string]bool{
	"write":     true,
	"append":    true,
	"delete":    true,
	"upload":    true,
	"uploadall": true,
	"move":      true,
	"rename":    true,
	"copy":      true,
}

var mutatingBuiltinFuncs = map[string]bool{
	"filewrite":     true,
	"fileappend":    true,
	"filedelete":    true,
	"fileupload":    true,
	"fileuploadall": true,
	"filemove":      true,
	"filecopy":      true,
	"entitysave":    true,
	"entitydelete":  true,
	"ormflush":      true,
}

func rangeHasStateWrite(fc *FileContext, text string, start, end int) bool {
	_, ok := firstStateWriteOffset(fc, text, start, end)

	return ok
}

func firstStateWriteOffset(fc *FileContext, text string, start, end int) (int, bool) {
	best := -1
	consider := func(off int) {
		if off < start || off >= end {
			return
		}

		if best < 0 || off < best {
			best = off
		}
	}

	// 1. <cfquery> with SQL DML (INSERT / UPDATE / DELETE / MERGE).
	queryTags := fc.Tags("cfquery")
	for i := range queryTags {
		t := &queryTags[i]
		if t.Close || t.Start < start || t.Start >= end {
			continue
		}

		closeIdx := findMatchingCloseTag(queryTags, i)
		if closeIdx < 0 {
			continue
		}

		bodyStart := t.End

		bodyEnd := queryTags[closeIdx].Start
		if bodyStart < bodyEnd && bodyEnd <= len(text) && sqlContainsDML(text[bodyStart:bodyEnd]) {
			consider(t.Start)
		}
	}

	// 2. <cffile> with a mutating action.
	for i := range fc.Tags("cffile") {
		t := &fc.Tags("cffile")[i]
		if t.Close || t.Start < start || t.Start >= end {
			continue
		}

		if action, ok := t.Attr("action"); ok && mutatingFileActions[strings.ToLower(strings.TrimSpace(action))] {
			consider(t.Start)
		}
	}

	// 3. Script write functions: queryExecute with DML, fileWrite/Delete/Upload, entitySave/Delete, ormFlush.
	for _, c := range fc.CodeCalls() {
		if c.Offset < start || c.Offset >= end {
			continue
		}

		lower := strings.ToLower(c.Name)
		if mutatingBuiltinFuncs[lower] {
			consider(c.Offset)

			continue
		}

		if lower == "queryexecute" && sqlContainsDML(c.ArgsText) {
			consider(c.Offset)
		}
	}

	return best, best >= 0
}

func findMatchingCloseTag(tags []parser.CFTag, openIdx int) int {
	depth := 1

	for j := openIdx + 1; j < len(tags); j++ {
		if tags[j].Close {
			depth--
			if depth == 0 {
				return j
			}
		} else if !strings.HasSuffix(tags[j].Text(), "/>") {
			depth++
		}
	}

	return -1
}

func sqlContainsDML(s string) bool {
	upper := strings.ToUpper(s)
	for _, kw := range []string{"INSERT ", "INSERT\t", "INSERT\n", "UPDATE ", "UPDATE\t", "UPDATE\n", "DELETE ", "DELETE\t", "DELETE\n", "MERGE "} {
		idx := strings.Index(upper, kw)
		if idx < 0 {
			continue
		}

		if idx == 0 || !lex.IsIdent(upper[idx-1]) {
			return true
		}
	}

	return false
}

func cfmAcceptsPostOrForm(text string, calls []CodeCall) bool {
	if parser.IndexFold(text, "form") < 0 && parser.IndexFold(text, "request_method") < 0 {
		return false
	}

	// Check structKeyExists(form, ...) or isDefined("form...") calls.
	for i := range calls {
		c := &calls[i]
		name := strings.ToLower(c.Name)
		args := strings.ToLower(c.ArgsText)

		if name == "structkeyexists" && strings.HasPrefix(strings.TrimSpace(args), "form") {
			return true
		}

		if name == "isdefined" && strings.Contains(args, "form.") {
			return true
		}
	}

	// Scan tokens for `form.<field>` or `cgi.request_method` compared to a mutating verb.
	sc := parser.NewSourceScanner(text)

	var prev parser.Token

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return false
		}

		if tok.Kind == parser.TokDot && prev.Kind == parser.TokIdent && strings.EqualFold(prev.Value, "form") {
			next := sc.NextSkipComments()
			if next.Kind == parser.TokIdent {
				return true
			}
		}

		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "request_method") && prev.Kind == parser.TokDot {
			if hasMutatingVerbSoon(sc) {
				return true
			}
		}

		prev = tok
	}
}

func hasMutatingVerbSoon(sc *parser.Scanner) bool {
	for range 4 {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return false
		}

		if tok.Kind == parser.TokString && hasMutatingHTTPVerb(unquoteToken(tok.Value)) {
			return true
		}
	}

	return false
}

// ---------------------------------------------------------------------------
// 2. CSRF_MISSING_FORM_TOKEN (OptIn, INFO)
// ---------------------------------------------------------------------------

var builtinCSRFFormHelpers = map[string]bool{
	"csrfgeneratetoken":      true,
	"csrf":                   true,
	"csrffield":              true,
	"csrftoken":              true,
	"authenticitytokenfield": true,
}

func checkCSRFMissingFormToken(fc *FileContext) []report.Issue {
	if csrfGlobalProtectionConfigured(fc) {
		return nil
	}

	text := fc.BlankedText()
	if parser.IndexFold(text, "<form") < 0 && parser.IndexFold(text, "<cfform") < 0 {
		return nil
	}

	calls := fc.CodeCalls()
	custom := csrfCustomFormHelpers(fc)

	var issues []report.Issue

	// 1. HTML <form ...>...</form>
	htmlTags := scanMarkupTags(fc, func(name string) bool {
		return name == "form" || name == "input"
	})

	for i := range htmlTags {
		t := &htmlTags[i]
		if t.close || t.name != "form" {
			continue
		}

		rawMethod, _ := markupTagAttr(t.body, "method")

		method := strings.TrimSpace(rawMethod)
		if method == "" || strings.Contains(method, "#") || !hasMutatingHTTPVerb(method) {
			continue
		}

		closeEnd := findMatchingMarkupFormClose(htmlTags, i, len(text))
		if formRangeHasCSRFToken(text, t.end, closeEnd, calls, htmlTags[i+1:], custom) {
			continue
		}

		msg := fmt.Sprintf("HTML <form method=%q> has no CSRF token helper (e.g. csrfGenerateToken(), #csrf()#, authenticityTokenField()) or CSRF hidden input.", method)
		issues = append(issues, fc.IssueAt(t.start, msg, "form"))
	}

	// 2. <cfform ...>...</cfform>
	cfForms := fc.Tags("cfform")
	for i := range cfForms {
		t := &cfForms[i]
		if t.Close || strings.HasSuffix(t.Text(), "/>") {
			continue
		}

		rawMethod, _ := t.Attr("method")

		method := strings.TrimSpace(rawMethod)
		if method == "" || strings.Contains(method, "#") || !hasMutatingHTTPVerb(method) {
			continue
		}

		closeIdx := findMatchingCloseTag(cfForms, i)

		closeEnd := len(text)
		if closeIdx >= 0 {
			closeEnd = cfForms[closeIdx].Start
		}

		if formRangeHasCSRFToken(text, t.End, closeEnd, calls, htmlTags, custom) {
			continue
		}

		msg := fmt.Sprintf("<cfform method=%q> has no CSRF token helper (e.g. csrfGenerateToken(), #csrf()#, authenticityTokenField()) or CSRF hidden input.", method)
		issues = append(issues, fc.IssueAt(t.Start, msg, "cfform"))
	}

	return issues
}

func findMatchingMarkupFormClose(tags []markupTag, openIdx, fallback int) int {
	depth := 1

	for j := openIdx + 1; j < len(tags); j++ {
		if tags[j].name != "form" {
			continue
		}

		if tags[j].close {
			depth--
			if depth == 0 {
				return tags[j].start
			}
		} else {
			depth++
		}
	}

	return fallback
}

func formRangeHasCSRFToken(text string, start, end int, calls []CodeCall, tags []markupTag, custom []string) bool {
	isHelper := func(name string) bool {
		if builtinCSRFFormHelpers[strings.ToLower(name)] {
			return true
		}

		return slices.ContainsFunc(custom, func(h string) bool {
			return strings.EqualFold(strings.TrimSpace(h), name)
		})
	}

	for i := range calls {
		c := &calls[i]
		if c.Offset < start || c.Offset >= end {
			continue
		}

		if isHelper(c.Name) {
			return true
		}
	}

	// Scan #...# interpolations in the form body (including HTML attribute
	// values like value="#csrfGenerateToken()#" and body text like #csrf()#),
	// skipping CFML/HTML comments.
	if start < end && end <= len(text) && formBodyHashesHaveHelper(text[start:end], isHelper) {
		return true
	}

	for i := range tags {
		t := &tags[i]
		if t.close || t.name != "input" || t.start < start || t.start >= end {
			continue
		}

		rawName, _ := markupTagAttr(t.body, "name")
		name := strings.ToLower(strings.TrimSpace(rawName))

		if strings.Contains(name, "csrf") || strings.Contains(name, "authenticitytoken") || name == "_token" || strings.HasSuffix(name, "_token") {
			return true
		}
	}

	return false
}

func formBodyHashesHaveHelper(body string, isHelper func(string) bool) bool {
	for i := 0; i < len(body); {
		rel := strings.IndexByte(body[i:], '#')
		if rel < 0 {
			return false
		}

		i += rel
		if i+1 < len(body) && body[i+1] == '#' {
			i += 2

			continue
		}

		end, _ := parser.HashExprEnd(body, i)
		if end <= i+1 {
			i++

			continue
		}

		if exprCallsHelper(body[i+1:end], isHelper) {
			return true
		}

		i = end + 1
	}

	return false
}

func exprCallsHelper(expr string, isHelper func(string) bool) bool {
	sc := parser.NewSourceScanner(expr)

	var prev parser.Token

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return false
		}

		if tok.Kind == parser.TokLParen && prev.Kind == parser.TokIdent && isHelper(prev.Value) {
			return true
		}

		prev = tok
	}
}
