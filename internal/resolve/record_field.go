package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// collectionRecordField resolves `holder.field` when `holder` is a struct
// record fetched from a component-owned keyed collection (e.g.
// `variables.tasks[ name ] = { task: oTask, future: "" }`, retrieved via
// `variables.tasks[ name ]` or a getter `getTaskRecord( name )` whose returns
// read `variables.tasks[ ... ]`).
//
// It returns a component only when at least one write to that record field
// proves a concrete component and every non-sentinel write agrees on it.
func (r *Resolver) collectionRecordField(variable string, line uint32, caller string, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	if pr == nil || ctx.depth >= maxAssignedDepth || strings.HasSuffix(variable, "[]") {
		return ""
	}

	holder, field, ok := strings.CutLast(variable, ".")
	if !ok || holder == "" || field == "" || strings.ContainsAny(field, "[]()") {
		return ""
	}

	assigns := pr.Assignments()
	if len(assigns) == 0 {
		return ""
	}

	coll := r.recordCollectionOf(holder, line, caller, pr, assigns)
	if coll == "" {
		return ""
	}

	next := ctx
	next.depth++

	var (
		resolved     string
		resolvedPath string
	)

	recordCandidate := func(comp string) bool {
		if comp == "" || comp == "$any" || strings.HasPrefix(comp, "$") || isPrimitiveRecordType(comp) {
			return false
		}

		p := r.ComponentPath(comp, baseDir)
		if p == "" {
			return false
		}

		if resolved == "" {
			resolved = comp
			resolvedPath = p

			return true
		}

		if strings.EqualFold(resolved, comp) || strings.EqualFold(resolvedPath, p) {
			return true
		}

		return false
	}

	// 1. Inspect struct-literal writes to `<coll>[...] = { ... }`.
	for i := range assigns {
		a := &assigns[i]
		if a.Op != parser.AssignSet || collectionKeyedBase(a.Target) != coll {
			continue
		}

		rhs := strings.TrimSpace(a.ValueText(pr.Content))
		if !strings.HasPrefix(rhs, "{") {
			continue
		}

		valExpr, found := structLiteralFieldExpr(rhs, field)
		if !found || isRecordSentinel(valExpr) {
			continue
		}

		writeLine := conv.Uint32(a.Line)
		writeCaller := pr.FuncScopeAt(a.Line).Name

		comp := r.resolveRecordValueExpr(valExpr, writeLine, writeCaller, pr, baseDir, next)
		if !recordCandidate(comp) {
			return ""
		}
	}

	// 2. Inspect field writes `<rec>.<field> = rhs` where `<rec>` is also a
	// record of the same collection (e.g. `taskRecord.future = taskRecord.task.start()`).
	fieldSuffix := "." + strings.ToLower(field)

	for i := range assigns {
		a := &assigns[i]
		if a.Op != parser.AssignSet {
			continue
		}

		targetLower := strings.ToLower(a.Target)
		if !strings.HasSuffix(targetLower, fieldSuffix) {
			continue
		}

		recHolder := a.Target[:len(a.Target)-len(fieldSuffix)]
		if recHolder == "" {
			continue
		}

		writeLine := conv.Uint32(a.Line)
		writeCaller := pr.FuncScopeAt(a.Line).Name

		if r.recordCollectionOf(recHolder, writeLine, writeCaller, pr, assigns) != coll {
			continue
		}

		rhs := strings.TrimSpace(a.ValueText(pr.Content))
		if isRecordSentinel(rhs) {
			continue
		}

		comp := r.resolveRecordValueExpr(rhs, writeLine, writeCaller, pr, baseDir, next)
		if !recordCandidate(comp) {
			return ""
		}
	}

	if resolved != "" {
		tr.addf("resolved %q to %q via %q struct-record field %q", variable, resolved, coll, field)
	}

	return resolved
}

// recordCollectionOf reports the normalized collection name (e.g. "tasks") if
// holder is a keyed read of that collection or was assigned from one (directly
// or through a same-file getter).
func (r *Resolver) recordCollectionOf(holder string, line uint32, caller string, pr *parser.ParseResult, assigns []parser.Assignment) string {
	if coll := collectionKeyedBase(holder); coll != "" {
		return coll
	}

	if strings.ContainsAny(holder, ".[]()") {
		return ""
	}

	// Find the nearest preceding assignment to holder in caller.
	var best *parser.Assignment

	for i := range assigns {
		a := &assigns[i]
		if a.Op != parser.AssignSet || conv.Uint32(a.Line) > line {
			continue
		}

		if pr.FuncScopeAt(a.Line).Name != caller {
			continue
		}

		target := parser.StripReceiverScope(a.Target)
		if !strings.EqualFold(target, holder) {
			continue
		}

		best = a
	}

	if best == nil {
		return ""
	}

	rhs := strings.TrimSpace(best.ValueText(pr.Content))
	if coll := collectionKeyedBase(rhs); coll != "" {
		return coll
	}

	// Check same-file getter call: `getTaskRecord(...)`, `this.getTaskRecord(...)`, `variables.getTaskRecord(...)`.
	if fnName := bareSameFileCallName(rhs); fnName != "" {
		return getterReturnedCollection(pr, fnName)
	}

	return ""
}

// collectionKeyedBase extracts the lowercased collection field name from a
// keyed read/write like `variables.tasks[name]` or `this.tasks[k]` or `tasks[k]`.
func collectionKeyedBase(expr string) string {
	s := strings.TrimSpace(expr)

	open := strings.IndexByte(s, '[')
	if open <= 0 || !strings.HasSuffix(s, "]") {
		return ""
	}

	// Ensure the closing bracket matches the first '[' (no trailing `.foo` or second `[`).
	depth := 0

	for i := open; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 && i != len(s)-1 {
				return ""
			}
		}
	}

	if depth != 0 {
		return ""
	}

	base := strings.TrimSpace(s[:open])
	lower := strings.ToLower(base)

	for _, prefix := range []string{"variables.", "this."} {
		if strings.HasPrefix(lower, prefix) {
			name := lower[len(prefix):]
			if name != "" && !strings.ContainsAny(name, ".[]() ") {
				return name
			}

			return ""
		}
	}

	if !strings.ContainsAny(lower, ".[]() ") {
		return lower
	}

	return ""
}

// bareSameFileCallName returns the function name if expr is a single call to a
// same-file method: `fn(...)`, `this.fn(...)`, or `variables.fn(...)`.
func bareSameFileCallName(expr string) string {
	s := strings.TrimSpace(expr)

	open := strings.IndexByte(s, '(')
	if open <= 0 || !strings.HasSuffix(s, ")") {
		return ""
	}

	// Verify the final ')' closes the first '('.
	depth := 0
	inStr := byte(0)

	for i := open; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr {
				inStr = 0
			}

			continue
		}

		switch c {
		case '"', '\'':
			inStr = c
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(s)-1 {
				return ""
			}
		}
	}

	if depth != 0 {
		return ""
	}

	head := strings.TrimSpace(s[:open])
	lower := strings.ToLower(head)

	for _, prefix := range []string{"this.", "variables."} {
		if strings.HasPrefix(lower, prefix) {
			head = head[len(prefix):]

			break
		}
	}

	if head == "" || strings.ContainsAny(head, ".[]() \t\r\n") {
		return ""
	}

	return head
}

// getterReturnedCollection returns the collection name if every `return` in
// same-file function fnName returns a keyed read `<coll>[...]`.
func getterReturnedCollection(pr *parser.ParseResult, fnName string) string {
	var fd *parser.FunctionDef

	for i := range pr.Funcs {
		if strings.EqualFold(pr.Funcs[i].Name, fnName) {
			fd = &pr.Funcs[i]

			break
		}
	}

	if fd == nil {
		return ""
	}

	body, _, ok := scriptFunction(allTokens(pr.Content), fd.Name, int(fd.Line))
	if !ok {
		return ""
	}

	var coll string

	for i := 0; i < len(body); i++ {
		if body[i].Kind == parser.TokIdent && strings.EqualFold(body[i].Value, "function") {
			// Skip nested closures so their returns don't count as the outer function's.
			j := i + 1
			for j < len(body) && body[j].Kind != parser.TokLBrace {
				j++
			}

			if j < len(body) {
				if end := producerGroupEnd(body, j, parser.TokLBrace, parser.TokRBrace); end >= 0 {
					i = end

					continue
				}
			}
		}

		if body[i].Kind != parser.TokIdent || !strings.EqualFold(body[i].Value, "return") {
			continue
		}

		// Collect expression tokens until ';' or newline or '}'.
		j := i + 1
		if j >= len(body) {
			return ""
		}

		start := body[j].Offset
		end := start
		retLine := body[i].Line
		bDepth := 0

		for j < len(body) {
			tok := body[j]
			if bDepth == 0 && (tok.Kind == parser.TokSemicolon || tok.Kind == parser.TokRBrace) {
				break
			}

			if bDepth == 0 && tok.Line > retLine && j > i+1 {
				break
			}

			switch tok.Kind {
			case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
				bDepth++
			case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
				bDepth--
			default:
			}

			end = tok.Offset + len(tok.Value)
			j++
		}

		if end <= start || end > len(pr.Content) {
			return ""
		}

		got := collectionKeyedBase(pr.Content[start:end])
		if got == "" {
			return ""
		}

		if coll == "" {
			coll = got
		} else if coll != got {
			return ""
		}
	}

	return coll
}

// structLiteralFieldExpr extracts the raw value expression for key `field`
// (case-insensitive) at the top level of a CFML struct literal `{ ... }`.
func structLiteralFieldExpr(literal, field string) (string, bool) {
	tokens := allTokens(literal)
	if len(tokens) < 2 || tokens[0].Kind != parser.TokLBrace {
		return "", false
	}

	closeIdx := producerGroupEnd(tokens, 0, parser.TokLBrace, parser.TokRBrace)
	if closeIdx < 0 {
		return "", false
	}

	inner := tokens[1:closeIdx]
	i := 0

	for i < len(inner) {
		keyTok := inner[i]

		var keyName string

		switch keyTok.Kind {
		case parser.TokIdent:
			keyName = keyTok.Value
		case parser.TokString:
			keyName = strings.Trim(keyTok.Value, "\"'")
		default:
			i++

			continue
		}

		if i+2 >= len(inner) || (inner[i+1].Kind != parser.TokColon && inner[i+1].Kind != parser.TokEquals) {
			i++

			continue
		}

		valStart := i + 2
		valEnd := valStart
		depth := 0

		for valEnd < len(inner) {
			tok := inner[valEnd]
			if depth == 0 && tok.Kind == parser.TokComma {
				break
			}

			switch tok.Kind {
			case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
				depth++
			case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
				depth--
			default:
			}

			valEnd++
		}

		if strings.EqualFold(keyName, field) && valEnd > valStart {
			startOff := inner[valStart].Offset

			endOff := inner[valEnd-1].Offset + len(inner[valEnd-1].Value)
			if startOff >= 0 && endOff <= len(literal) && endOff > startOff {
				return strings.TrimSpace(literal[startOff:endOff]), true
			}
		}

		i = valEnd + 1
	}

	return "", false
}

// isRecordSentinel reports whether expr is an empty/placeholder initializer
// (like `""`, `nullValue()`, `javacast("null", "")`) rather than an object.
func isRecordSentinel(expr string) bool {
	s := strings.TrimSpace(expr)
	if s == "" || s == `""` || s == `''` {
		return true
	}

	lower := strings.ToLower(s)

	return lower == "nullvalue()" || lower == "null"
}

// resolveRecordValueExpr resolves a value expression written into a struct
// record field (a local variable, a `new Foo()`, or a method call like
// `taskRecord.task.start()`).
func (r *Resolver) resolveRecordValueExpr(expr string, line uint32, caller string, pr *parser.ParseResult, baseDir string, ctx lookupCtx) string {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return ""
	}

	// 1. Simple variable / dotted identifier (e.g. `oTask`).
	if isSimpleIdentPath(expr) {
		if comp, _ := r.receiverComponentD(expr, line, caller, "", pr, baseDir, nil, ctx); comp != "" && comp != "$any" {
			return comp
		}

		// If the enclosing function has an explicit component return type and
		// returns this variable (`return oTask`), CFML guarantees its type.
		if comp := returnedVarType(pr, caller, expr); comp != "" {
			return comp
		}

		return ""
	}

	// 2. Method call chain (e.g. `taskRecord.task.start()`).
	if recv, calls, ok := callChain(expr); ok && len(calls) > 0 {
		var comp string
		if recv != "" {
			comp, _ = r.receiverComponentD(recv, line, caller, calls[0].name, pr, baseDir, nil, ctx)
		} else {
			comp = r.recordLocalMethodReturn(pr, calls[0].name)
			calls = calls[1:]
		}

		for _, c := range calls {
			if comp == "" || comp == "$any" || strings.HasPrefix(comp, "$") {
				return ""
			}

			fd := r.ResolveFunc(comp, c.name, baseDir)
			if fd == nil {
				return ""
			}

			comp = r.funcDefReturnComponent(fd, comp)
		}

		return comp
	}

	return ""
}

func isSimpleIdentPath(s string) bool {
	if s == "" {
		return false
	}

	for i := range len(s) {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$' || c == '.' {
			continue
		}

		return false
	}

	return true
}

// returnedVarType returns the enclosing function's declared component return
// type when that function explicitly returns varName (`return oTask`).
func returnedVarType(pr *parser.ParseResult, caller, varName string) string {
	if pr == nil || caller == "" || varName == "" {
		return ""
	}

	var fd *parser.FunctionDef

	for i := range pr.Funcs {
		if strings.EqualFold(pr.Funcs[i].Name, caller) {
			fd = &pr.Funcs[i]

			break
		}
	}

	if fd == nil {
		return ""
	}

	ret := declaredOrInferredReturn(fd, "")
	if ret == "" {
		return ""
	}

	body, _, ok := scriptFunction(allTokens(pr.Content), fd.Name, int(fd.Line))
	if !ok {
		return ""
	}

	for i := 0; i+1 < len(body); i++ {
		if body[i].Kind == parser.TokIdent && strings.EqualFold(body[i].Value, "return") &&
			body[i+1].Kind == parser.TokIdent && strings.EqualFold(body[i+1].Value, varName) {
			if i+2 >= len(body) || body[i+2].Kind == parser.TokSemicolon || body[i+2].Kind == parser.TokRBrace || body[i+2].Line > body[i+1].Line {
				return ret
			}
		}
	}

	return ""
}

func (r *Resolver) recordLocalMethodReturn(pr *parser.ParseResult, method string) string {
	for i := range pr.Funcs {
		if strings.EqualFold(pr.Funcs[i].Name, method) {
			return r.funcDefReturnComponent(&pr.Funcs[i], "")
		}
	}

	return ""
}

func (r *Resolver) funcDefReturnComponent(fd *parser.FunctionDef, owner string) string {
	if fd == nil {
		return ""
	}

	if ret := r.ReturnComponentOf(fd); ret != "" && ret != "$any" && !strings.HasPrefix(ret, "$") && !isPrimitiveRecordType(ret) {
		if strings.EqualFold(ret, "this") && owner != "" {
			return owner
		}

		return ret
	}

	if ret := declaredOrInferredReturn(fd, owner); ret != "" {
		return ret
	}

	// If an overriding method omits returntype (e.g. `function start() { return super.start(); }`),
	// inherit the base method's declared return type.
	if !fd.URI.IsFile() {
		return ""
	}

	cfcPath := fileuri.Path(fd.URI)

	ext, ok := r.declaredExtendsOf(cfcPath, fd.URI)
	if !ok || ext == "" {
		return ""
	}

	parent := r.ComponentPath(ext, filepath.Dir(cfcPath))
	if parent == "" {
		return ""
	}

	parentFD := r.LookupFuncWithExtends(parent, fd.Name)
	if parentFD == nil {
		return ""
	}

	if ret := r.ReturnComponentOf(parentFD); ret != "" && ret != "$any" && !strings.HasPrefix(ret, "$") && !isPrimitiveRecordType(ret) {
		return ret
	}

	return declaredOrInferredReturn(parentFD, owner)
}

func declaredOrInferredReturn(fd *parser.FunctionDef, owner string) string {
	if fd == nil {
		return ""
	}

	for _, candidate := range []string{fd.ReturnType, fd.ReturnComponent} {
		if candidate == "" || candidate == "$any" || strings.HasPrefix(candidate, "$") {
			continue
		}

		if strings.EqualFold(candidate, "this") && owner != "" {
			return owner
		}

		if isPrimitiveRecordType(candidate) {
			continue
		}

		return candidate
	}

	return ""
}

func isPrimitiveRecordType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "any", "void", "string", "numeric", "boolean", "array", "struct", "query",
		"date", "binary", "uuid", "guid", "xml", "function", "closure", "component",
		"object", "variablename":
		return true
	}

	return false
}
