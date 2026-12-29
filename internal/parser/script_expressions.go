// Reading the component an expression names: new, createObject, imports, entityNew and the instantiations found.

package parser

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
)

// readNewComponent reads the component path after "new" keyword, and
// records the instantiation.
func (p *scriptParser) readNewComponent() string {
	at := p.sc.PeekSkipComments()
	comp := p.readNewComponentPath()
	p.addInstantiation(comp, at)

	return comp
}

// addInstantiation records that comp is built by the construction starting
// at tok. Gated as a call is (addCall): only a parse that extracts every
// call wants it, not one recording a few names' (call_names.go). A look ahead that rewinds and walks the same text again records
// the same token, which is kept once. The token's offset is the file's where
// the parse knows its origin: an interpolation's scanner, and every <cfset>
// a tag file hands over, count from zero, and two constructions on one line
// were the same entry.
func (p *scriptParser) addInstantiation(comp string, tok Token) {
	if !p.extractCalls || p.callNames() != nil || comp == "" || strings.HasPrefix(comp, "$") {
		return
	}

	at := tok.Offset
	if p.baseOffset >= 0 {
		at += p.baseOffset
	}

	in := Instantiation{Component: comp, Line: conv.Uint32(p.baseLine + int(tok.Line)), at: at}
	if p.extras == nil {
		p.extras = &scriptExtras{}
	}

	if !slices.Contains(p.extras.instantiations, in) {
		p.extras.instantiations = append(p.extras.instantiations, in)
	}
}

// instantiationsFound is what addInstantiation recorded.
func (p *scriptParser) instantiationsFound() []Instantiation {
	if p.extras == nil {
		return nil
	}

	return p.extras.instantiations
}

// readNewComponentPath reads the component path after "new" keyword.
func (p *scriptParser) readNewComponentPath() string {
	tok := p.sc.NextSkipComments()
	if tok.Kind == TokString {
		p.scanInterpolation(tok) // new "#path()#"()

		return unquote(tok.Value)
	}

	if tok.Kind != TokIdent {
		return ""
	}

	// Lucee's type prefix: `new java:java.io.File(…)`, `new cfml:models.Base(…)`.
	// The prefix is not part of the path — reading it as one yields a component
	// literally named "java", which then fails every method check against it.
	if (identEq(tok.Value, "java") || identEq(tok.Value, "cfml")) &&
		p.sc.PeekSkipComments().Kind == TokColon {
		p.sc.NextSkipComments() // consume the ':'

		path := p.readDottedPath(p.sc.NextSkipComments())

		if identEq(tok.Value, "cfml") {
			return p.applyImport(path)
		}

		// `java:` names a Java class, so it resolves through the same
		// javaStubsPath machinery as createObject("java", …).
		if path == "" {
			return ""
		}

		return p.resolveCall("createObject(\"java\",\"" + path + "\")")
	}

	// An inline component, `new component { … }` (Lucee), has no file to
	// name: its type is the body that follows. It was read as a path, a
	// component literally called "component", which then failed every
	// method check against it.
	//
	// It may carry attributes before the body (`new component accessors=true
	// { … }`, `javaSettings='…'`), which are consumed here: left to the
	// statement scan, `accessors=true` declared a variable called accessors.
	// A path would continue with a dot or a parenthesis, never a name.
	if identEq(tok.Value, "component") {
		switch p.sc.PeekSkipComments().Kind {
		case TokLBrace:
			return "$any"
		case TokIdent:
			if p.skipInlineComponentAttrs() {
				return "$any"
			}
		default:
		}
	}

	return p.applyImport(p.readDottedPath(tok))
}

// skipInlineComponentAttrs consumes the attributes between `new component`
// and its body, `name` or `name=value` pairs, and reports whether the body's
// `{` follows them. The scanner is restored when it does not.
func (p *scriptParser) skipInlineComponentAttrs() bool {
	saved := p.sc.Save()

	for p.sc.PeekSkipComments().Kind == TokIdent {
		p.sc.NextSkipComments()

		if p.sc.PeekSkipComments().Kind != TokEquals {
			continue
		}

		p.sc.NextSkipComments()

		switch p.sc.NextSkipComments().Kind {
		case TokString, TokIdent, TokNumber:
		default:
			p.sc.Restore(saved)

			return false
		}
	}

	if p.sc.PeekSkipComments().Kind == TokLBrace {
		return true
	}

	p.sc.Restore(saved)

	return false
}

// parseImport records `import models.User;`, so a later `new User()` resolves
// to models.User rather than to a component literally called User.
//
// Keep wildcard packages separate from explicit names. A bare constructor
// can use one only when the workspace confirms the qualified component.
func (p *scriptParser) parseImport() {
	tok := p.sc.NextSkipComments()
	java := tok.Kind == TokIdent && strings.EqualFold(tok.Value, "java") && p.sc.PeekSkipComments().Kind == TokColon

	if java {
		p.sc.NextSkipComments() // consume ':'
		tok = p.sc.NextSkipComments()
	}

	if tok.Kind == TokString {
		p.parseQuotedImport(unquote(tok.Value))

		return
	}

	path := p.readPath(tok, true)
	if pkg, ok := strings.CutSuffix(path, ".*"); ok {
		if p.extras != nil && p.extras.importPath != nil && pkg != "" {
			if p.imports == nil {
				p.imports = make(map[string]string)
			}

			p.imports[path] = pkg
		}

		return
	}

	if path == "" {
		return
	}

	_, last, ok := strings.CutLast(path, ".")
	if !ok {
		return
	}

	if last == "" || last == "*" {
		return
	}

	if p.imports == nil {
		p.imports = make(map[string]string, 4)
	}

	// A JDK class is accepted by its path; any other Java class is what
	// `new java:` would make of it (applyImport).
	if java && !lex.HasPrefixFold(path, "java.") && !lex.HasPrefixFold(path, "javax.") {
		path = javaImport + path
	}

	p.imports[strings.ToLower(last)] = path
}

// parseQuotedImport records `import "com.x.Class";`. The quoted form is how
// Lucee brings in a Java class (the component's javaSettings supply its jar),
// which the parser cannot see, so the bare name is a value of unknown shape.
func (p *scriptParser) parseQuotedImport(path string) {
	_, last, ok := strings.CutLast(path, ".")
	if !ok || last == "" || last == "*" {
		return
	}

	if p.imports == nil {
		p.imports = make(map[string]string, 4)
	}

	p.imports[strings.ToLower(last)] = "$any"
}

// applyImport rewrites a bare component name that an import brought into scope.
// A dotted path is already qualified and is left alone.
func (p *scriptParser) applyImport(comp string) string {
	if comp == "" || len(p.imports) == 0 || strings.ContainsRune(comp, '.') {
		return comp
	}

	var buf foldScratch
	if full, ok := p.imports[string(buf.lowerFold(comp))]; ok {
		if class, ok := strings.CutPrefix(full, javaImport); ok {
			return p.javaComponent(class)
		}

		return full
	}

	if p.extras != nil && p.extras.importPath != nil {
		return p.wildcardComponent(comp)
	}

	return comp
}

// javaImport marks an import of a Java class from outside the JDK.
const javaImport = "java:"

// javaComponent is what a Java class written as `java:` names is: what the
// resolvers make of createObject("java", …), a stub where there is one, and
// otherwise of unknown shape.
func (p *scriptParser) javaComponent(class string) string {
	if comp := p.resolveCall("createObject(\"java\",\"" + class + "\")"); comp != "" {
		return comp
	}

	return "$any"
}

// AmbiguousImport marks competing files. An ordinary component union
// would let a method on just one alternative hide the ambiguity.
const AmbiguousImport = "$ambiguousImport:"

func (p *scriptParser) wildcardComponent(name string) string {
	var matches []string

	for key, pkg := range p.imports {
		if strings.HasSuffix(key, ".*") {
			matches = append(matches, pkg+"."+name)
		}
	}

	slices.Sort(matches)

	seen := map[string]bool{}

	found := matches[:0]
	for _, candidate := range matches {
		if file := p.extras.importPath(candidate); file != "" && !seen[file] {
			seen[file] = true

			found = append(found, candidate)
		}
	}

	switch len(found) {
	case 0:
		return name
	case 1:
		return found[0]
	default:
		return AmbiguousImport + strings.Join(found, ", ")
	}
}

// readDottedPath continues a dotted path from an identifier already read,
// returning "" if that token was not an identifier.
func (p *scriptParser) readDottedPath(tok Token) string {
	return p.readPath(tok, false)
}

func (p *scriptParser) readPath(tok Token, allowWildcard bool) string {
	if tok.Kind != TokIdent {
		return ""
	}

	var comp chainBuilder

	comp.reset(tok.Value)

	for {
		if p.sc.PeekSkipComments().Kind == TokDot {
			p.sc.NextSkipComments()

			next := p.sc.NextSkipComments()
			if allowWildcard && next.Kind == TokStar {
				return comp.String() + ".*"
			}

			if next.Kind == TokIdent {
				comp.writeDot()
				comp.writeString(next.Value)
			}
		} else {
			break
		}
	}

	return comp.String()
}

// readCreateObjectComponent reads the component path from createObject("component","path")
// or resolves createObject("java","class") via configured resolvers. Scanner is left at the
// closing ) so the caller can consume it and scan for chained calls.
func (p *scriptParser) readCreateObjectComponent() string {
	at := p.sc.PeekSkipComments()
	comp := p.readCreateObjectPath()
	p.addInstantiation(comp, at)

	return comp
}

// readCreateObjectPath reads what createObject's arguments name.
func (p *scriptParser) readCreateObjectPath() string {
	if p.sc.NextSkipComments().Kind != TokLParen {
		return ""
	}

	arg1 := p.sc.NextSkipComments()
	if arg1.Kind == TokIdent && (p.sc.PeekSkipComments().Kind == TokEquals || p.sc.PeekSkipComments().Kind == TokColon) {
		return p.readNamedCreateObjectPath(arg1)
	}

	if arg1.Kind != TokString {
		return ""
	}

	arg1Val := unquote(arg1.Value)

	// `createObject( "models.User" )`: a component is what is made by default.
	if p.sc.PeekSkipComments().Kind == TokRParen && !identEq(arg1Val, "component") {
		return arg1Val
	}

	if p.sc.NextSkipComments().Kind != TokComma {
		return ""
	}

	arg2 := p.sc.NextSkipComments()
	if arg2.Kind == TokRParen || arg2.Kind == TokEOF {
		return ""
	}

	// A path computed at run time — createObject( "component",
	// drivernames[ type ] ), "pkg." & name — names whichever component the
	// program picks, as an unmapped #...# in a literal path does, and is
	// dynamic for the same reason. Nothing was recorded for it, so every call
	// on the variable was "no component ref", and the scan stopped inside the
	// argument.
	if arg2.Kind != TokString || !p.atArgEnd() {
		p.skipComputedArg(arg2)

		return "$any"
	}

	return p.createObjectTarget(arg1Val, unquote(arg2.Value))
}

// readNamedCreateObjectPath reads Lucee's named arguments in either order.
// Unknown options may contain calls, which are scanned as in a computed path.
func (p *scriptParser) readNamedCreateObjectPath(key Token) string {
	var kind, path string

	for key.Kind == TokIdent {
		assign := p.sc.NextSkipComments()
		if assign.Kind != TokEquals && assign.Kind != TokColon {
			return ""
		}

		value := p.sc.NextSkipComments()
		if value.Kind == TokRParen || value.Kind == TokEOF {
			return ""
		}

		literal := value.Kind == TokString && p.atArgEnd()

		switch {
		case identEq(key.Value, "type"), identEq(key.Value, "componentType"):
			kind = ""
			if literal {
				kind = unquote(value.Value)
			}
		case identEq(key.Value, "classname"), identEq(key.Value, "component"), identEq(key.Value, "class"):
			path = "$any"
			if literal {
				path = unquote(value.Value)
			}
		}

		if !literal {
			p.skipComputedArg(value)
		}

		switch p.sc.PeekSkipComments().Kind {
		case TokRParen:
			if kind == "" || path == "" {
				return ""
			}

			if path == "$any" {
				return path
			}

			return p.createObjectTarget(kind, path)
		case TokComma:
			p.sc.NextSkipComments()
			key = p.sc.NextSkipComments()
		default:
			return ""
		}
	}

	return ""
}

func (p *scriptParser) createObjectTarget(kind, path string) string {
	if identEq(kind, "component") {
		return path
	}

	// Non-component createObject (e.g. java) — try resolvers.
	return p.resolveCall("createObject(\"" + kind + "\",\"" + path + "\")")
}

// atArgEnd reports whether the next token ends an argument.
func (p *scriptParser) atArgEnd() bool {
	k := p.sc.PeekSkipComments().Kind

	return k == TokRParen || k == TokComma
}

// skipComputedArg consumes the rest of an argument whose first token, first,
// is already consumed, recording the calls it makes, and stops before the ,
// or ) that ends it.
func (p *scriptParser) skipComputedArg(first Token) {
	depth := 0

	for tok := first; ; tok = p.sc.NextSkipComments() {
		switch tok.Kind {
		case TokLParen, TokLBracket, TokLBrace:
			depth++
		case TokRParen, TokRBracket, TokRBrace:
			depth--

			p.handleLiteralToken(tok)
		case TokIdent:
			p.scanNestedCall(tok)
		case TokString:
			p.handleLiteralToken(tok)
		case TokEOF:
			return
		default:
		}

		if next := p.sc.PeekSkipComments().Kind; next == TokEOF || (depth <= 0 && (next == TokRParen || next == TokComma)) {
			return
		}
	}
}

// readEntityNewComponent reads the entity name from entityNew("Name").
func (p *scriptParser) readEntityNewComponent() string {
	if p.sc.NextSkipComments().Kind != TokLParen {
		return ""
	}

	arg := p.sc.NextSkipComments()
	if arg.Kind != TokString {
		return ""
	}

	return p.entityArg(arg)
}

// entityArg is the entity the string arg names, or $any when the name is
// computed: entityNew( "Comp" & nbr ) is no entity called Comp.
func (p *scriptParser) entityArg(arg Token) string {
	if next := p.sc.PeekSkipComments().Kind; next != TokRParen && next != TokComma {
		return "$any"
	}

	return entityRef(unquote(arg.Value))
}

// EntityPrefix marks a component named as an ORM entity, by entityNew() or
// entityLoad(): the name is an entityname, which the resolver looks up as
// one before reading it as a path. Read as a path, entityNew( "question" ) in
// FW/1's services/question.cfc named that service, beside it.
const EntityPrefix = "entity:"

// entityRef is name marked as an entity name, or "" for none.
func entityRef(name string) string {
	if name == "" || name == "$any" {
		return name
	}

	return EntityPrefix + name
}
