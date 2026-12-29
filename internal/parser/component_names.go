package parser

import (
	"cmp"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// ComponentName is a component named in the source, and the offset it is at.
type ComponentName struct {
	Name  string
	Start int
}

// ComponentNames is every place content names a component, in order: what it
// extends, implements, imports, constructs and calls statically, what
// isInstanceOf asks, the types of its properties, arguments and returns, and
// the entity a property relates to. It reads the text alone, so
// a type is anything that is no type of the language's own; whether a
// component has the name is the caller's to ask.
func ComponentNames(content string) []ComponentName {
	var names []ComponentName

	add := func(name string, start int) { names = append(names, ComponentName{name, start}) }

	header, open, ok := ComponentDeclarationSpan(content)
	if !ok {
		header, open = -1, -1
	}

	for _, reg := range ClassifyRegions(content) {
		switch reg.Kind {
		case RegionScript:
			componentTokens(reg.Text, reg.Offset, header, open, add)
		case RegionTag:
			for _, tag := range CFTags(reg.Text, "cfcomponent", "cfinterface", "cfinvoke", "cfobject", "cfset", "cfreturn", "cfif", "cfelseif", "cffunction", "cfargument", "cfproperty") {
				if tag.Close {
					continue
				}

				start := reg.Offset + tag.Start
				end := start

				switch tag.Name {
				case "cfcomponent", "cfinterface", "cfinvoke", "cfobject":
					end = reg.Offset + tag.End
				case "cffunction":
					typeAttribute(tag.Text(), "returntype", start, add)

					continue
				case "cfargument", "cfproperty":
					typeAttribute(tag.Text(), "type", start, add)

					if tag.Name == "cfproperty" {
						if cfc := attributeValue(allTokens(tag.Text()), "cfc"); cfc != nil {
							componentLiteral(cfc, start, false, add)
						}
					}

					continue
				}

				componentTokens(tag.Text(), start, start, end, add)
			}
		case RegionSkip:
		}
	}

	slices.SortStableFunc(names, func(a, b ComponentName) int { return cmp.Compare(a.Start, b.Start) })

	return names
}

func allTokens(src string) []Token {
	sc := NewSourceScanner(src)
	toks := make([]Token, 0, len(src)/6)

	for t := sc.NextSkipComments(); t.Kind != TokEOF; t = sc.NextSkipComments() {
		toks = append(toks, t)
	}

	return toks
}

// Only tokens in a reference context qualify. String tokens remain opaque
// except when they are the actual argument or attribute being renamed.
func componentTokens(src string, base, header, open int, add func(name string, start int)) {
	tokens := allTokens(src)
	for i := range tokens {
		t := &tokens[i]
		if t.Kind != TokIdent || (i > 0 && tokens[i-1].Kind == TokDot) {
			continue
		}

		rest := tokens[i+1:]

		switch strings.ToLower(t.Value) {
		case "import", "new":
			if len(rest) > 0 {
				componentOperand(src, rest, base, strings.EqualFold(t.Value, "new"), add)
			}
		case "createobject":
			createdComponent(rest, base, add)
		case "invoke", "getcomponentmetadata":
			// The other form of invoke takes an object: `invoke( user, "save" )`.
			if len(rest) > 2 && rest[0].Kind == TokLParen && rest[1].Kind == TokString {
				componentLiteral(&rest[1], base, false, add)
			} else if len(rest) > 1 && rest[0].Kind == TokIdent && rest[1].Kind == TokEquals {
				componentAttribute(rest, base, add)
			}
		case "object":
			if len(rest) > 1 && rest[0].Kind == TokIdent && rest[1].Kind == TokEquals {
				componentAttribute(rest, base, add)
			}
		case "cfinvoke", "cfobject":
			if last := closingParen(rest); last > 0 {
				componentAttribute(rest[1:last], base, add)
			}
		case "isinstanceof":
			if last := closingParen(rest); last > 1 && rest[last-1].Kind == TokString && rest[last-2].Kind == TokComma {
				typeLiteral(&rest[last-1], base, add)
			}
		case "function":
			functionTypes(src, tokens, i, base, add)
		case "property":
			// The last property may have ended without a semicolon.
			if afterStatement(tokens, i) || tokens[i-1].Kind == TokString || NewlineEndsStatement(src, tokens[i-1], tokens[i]) {
				propertyType(src, rest, base, add)
			}
		case "component", "extends", "implements":
			if base+t.Offset < header || base+t.Offset >= open || len(rest) < 2 || rest[0].Kind != TokEquals {
				continue
			}

			component := strings.EqualFold(t.Value, "component")
			if rest[1].Kind != TokString {
				if !component { // extends=models.Base
					componentOperand(src, rest[1:], base, false, add)
				}

				continue
			}

			if component && !lex.HasPrefixFold(src, "<cfinvoke") && !lex.HasPrefixFold(src, "<cfobject") {
				continue
			}

			componentLiteral(&rest[1], base, !component, add)
		}
	}

	staticComponents(src, tokens, base, add)
}

// staticComponents adds the component of each `models.User::find()`.
func staticComponents(src string, tokens []Token, base int, add func(name string, start int)) {
	for i := 1; i < len(tokens); i++ {
		if tokens[i].Kind != TokDoubleColon || tokens[i-1].Kind != TokIdent {
			continue
		}

		at := i - 1
		for at > 1 && tokens[at-1].Kind == TokDot && tokens[at-2].Kind == TokIdent {
			at -= 2
		}

		// `super::x()` and `static::x()` are the component itself, and `java:`
		// names a class.
		if at == i-1 && (identEq(tokens[at].Value, "super") || identEq(tokens[at].Value, "static")) || at > 1 && tokens[at-1].Kind == TokColon && identEq(tokens[at-2].Value, "java") {
			continue
		}

		start, end := tokens[at].Offset, tokens[i-1].Offset+len(tokens[i-1].Value)
		add(src[start:end], base+start)
	}
}

// createdComponent adds what createObject makes, given the tokens after the
// word: `( "component", "models.User" )`, `( "models.User" )` or
// `( type="component", component="models.User" )`.
func createdComponent(rest []Token, base int, add func(name string, start int)) {
	switch last := closingParen(rest); {
	case isComponentCreation(rest):
		componentLiteral(&rest[3], base, false, add)
	case last == 2 && rest[1].Kind == TokString:
		if !identEq(unquote(rest[1].Value), "component") {
			componentLiteral(&rest[1], base, false, add)
		}
	case last > 3 && rest[1].Kind == TokIdent:
		args := rest[1:last]
		if kind := attributeValue(args, "type", "componenttype"); kind != nil && identEq(unquote(kind.Value), "component") {
			componentAttribute(args, base, add)
		}
	}
}

// componentAttribute adds the string tokens give as `component=`, looking no
// further than the statement or argument list they are the attributes of.
func componentAttribute(tokens []Token, base int, add func(name string, start int)) {
	if value := attributeValue(tokens, "component", "classname", "class"); value != nil {
		componentLiteral(value, base, false, add)
	}
}

// attributeValue is the string given to the first attribute with one of names,
// or nil.
func attributeValue(tokens []Token, names ...string) *Token {
	depth := 0

	for i := 0; i+2 < len(tokens); i++ {
		switch tokens[i].Kind {
		case TokSemicolon, TokLBrace:
			return nil
		case TokLParen, TokLBracket:
			depth++
		case TokRParen, TokRBracket:
			depth--
		case TokIdent:
			if depth != 0 || tokens[i+1].Kind != TokEquals && tokens[i+1].Kind != TokColon || tokens[i+2].Kind != TokString {
				continue
			}

			for _, name := range names {
				if identEq(tokens[i].Value, name) {
					return &tokens[i+2]
				}
			}
		default:
		}
	}

	return nil
}

func isComponentCreation(rest []Token) bool {
	return len(rest) >= 5 && rest[0].Kind == TokLParen && rest[1].Kind == TokString && strings.EqualFold(strings.Trim(rest[1].Value, "\"'"), "component") && rest[2].Kind == TokComma && rest[3].Kind == TokString && (rest[4].Kind == TokRParen || rest[4].Kind == TokComma)
}

func componentOperand(src string, tokens []Token, base int, constructor bool, add func(name string, start int)) {
	if tokens[0].Kind == TokString {
		if !constructor || (len(tokens) > 1 && tokens[1].Kind == TokLParen) {
			componentLiteral(&tokens[0], base, false, add)
		}

		return
	}

	if tokens[0].Kind != TokIdent {
		return
	}

	n := 1
	for n+1 < len(tokens) && tokens[n].Kind == TokDot && tokens[n+1].Kind == TokIdent {
		n += 2
	}

	if constructor && (n == len(tokens) || tokens[n].Kind != TokLParen) {
		return
	}

	start, end := tokens[0].Offset, tokens[n-1].Offset+len(tokens[n-1].Value)
	add(src[start:end], base+start)
}

func componentLiteral(t *Token, base int, list bool, add func(name string, start int)) {
	if len(t.Value) < 2 || t.Value[0] != t.Value[len(t.Value)-1] || (!list && strings.Contains(t.Value, ",")) {
		return
	}

	start := base + t.Offset + 1
	for part := range strings.SplitSeq(t.Value[1:len(t.Value)-1], ",") {
		value := strings.TrimSpace(part)
		if value != "" {
			add(value, start+strings.Index(part, value))
		}

		start += len(part) + 1
	}
}

// languageTypes are the types that never name a component: CFML's own, and
// those cfparam and cfargument validate.
var languageTypes = map[string]bool{
	"any": true, "array": true, "binary": true, "boolean": true, "char": true, "closure": true, "collection": true,
	"component": true, "creditcard": true, "date": true, "datetime": true, "double": true, "email": true,
	"eurodate": true, "float": true, "function": true, "guid": true, "int": true, "integer": true, "lambda": true,
	"long": true, "node": true, "number": true, "numeric": true, "object": true, "query": true, "range": true,
	"regex": true, "regular_expression": true, "short": true, "social_security_number": true, "ssn": true,
	"string": true, "struct": true, "telephone": true, "time": true, "timespan": true, "udf": true, "url": true,
	"usdate": true, "uuid": true, "variablename": true, "void": true, "xml": true, "zipcode": true,
}

// functionModifiers are the words that may stand before a function's return
// type, or before `function` where there is none.
var functionModifiers = map[string]bool{
	"public": true, "private": true, "remote": true, "package": true, "static": true,
	"final": true, "abstract": true, "default": true,
}

func addType(name string, start int, add func(name string, start int)) {
	if name != "" && !languageTypes[strings.ToLower(name)] {
		add(name, start)
	}
}

// typeLiteral adds the type a string holds: `"models.User"` or `"models.User[]"`.
func typeLiteral(t *Token, base int, add func(name string, start int)) {
	if len(t.Value) < 2 || t.Value[0] != t.Value[len(t.Value)-1] {
		return
	}

	name := t.Value[1 : len(t.Value)-1]
	if strings.TrimSpace(name) == name {
		addType(strings.TrimSuffix(name, "[]"), base+t.Offset+1, add)
	}
}

// typeAttribute adds the type that a tag's attribute attr gives.
func typeAttribute(tag, attr string, base int, add func(name string, start int)) {
	tokens := allTokens(tag)
	for i := range len(tokens) - 2 {
		if tokens[i].Kind == TokIdent && strings.EqualFold(tokens[i].Value, attr) && tokens[i+1].Kind == TokEquals && tokens[i+2].Kind == TokString {
			typeLiteral(&tokens[i+2], base, add)

			return
		}
	}
}

// dottedType reads the type at the start of tokens, returning how many it
// takes with any `[]` after it, or 0 when there is none.
func dottedType(src string, tokens []Token) (name string, start, n int) {
	if len(tokens) == 0 || tokens[0].Kind != TokIdent {
		return "", 0, 0
	}

	n = 1
	for n+1 < len(tokens) && tokens[n].Kind == TokDot && tokens[n+1].Kind == TokIdent {
		n += 2
	}

	start = tokens[0].Offset
	name = src[start : tokens[n-1].Offset+len(tokens[n-1].Value)]

	if n+1 < len(tokens) && tokens[n].Kind == TokLBracket && tokens[n+1].Kind == TokRBracket {
		n += 2
	}

	return name, start, n
}

// functionTypes adds the types in the header of the function whose keyword is
// tokens[at]: what a named one returns, and those of its arguments.
func functionTypes(src string, tokens []Token, at, base int, add func(name string, start int)) {
	params := tokens[at+1:]

	if len(params) > 0 && params[0].Kind == TokIdent {
		if start := returnTypeStart(src, tokens, at); start < at {
			name, offset, _ := dottedType(src, tokens[start:at])
			addType(name, base+offset, add)
		}

		params = params[1:]
	}

	last := closingParen(params)
	if last < 0 {
		return
	}

	params = params[1:last]

	for i := 0; i < len(params); i++ {
		if params[i].Kind == TokIdent && strings.EqualFold(params[i].Value, "required") && i+1 < len(params) && params[i+1].Kind == TokIdent {
			i++
		}

		name, offset, n := dottedType(src, params[i:])
		if n > 0 && i+n < len(params) && params[i+n].Kind == TokIdent && !isAttribute(params[i+n:]) {
			addType(name, base+offset, add)
		}

		for depth := 0; i < len(params); i++ {
			switch params[i].Kind {
			case TokLParen, TokLBrace, TokLBracket:
				depth++
			case TokRParen, TokRBrace, TokRBracket:
				depth--
			default:
			}

			if depth == 0 && params[i].Kind == TokComma {
				break
			}
		}
	}
}

// isAttribute reports whether tokens start with an attribute of the argument
// before them, as in `x hint="…"`, and not with an argument and its default.
func isAttribute(tokens []Token) bool {
	switch strings.ToLower(tokens[0].Value) {
	case "type", "hint", "displayname":
		return len(tokens) > 2 && tokens[1].Kind == TokEquals && tokens[2].Kind == TokString
	default:
		return false
	}
}

// returnTypeStart is where the return type before tokens[at] starts, or at when
// it has none. The words before `function` are a type only where a declaration
// may start.
func returnTypeStart(src string, tokens []Token, at int) int {
	i := at
	if i > 2 && tokens[i-1].Kind == TokRBracket && tokens[i-2].Kind == TokLBracket {
		i -= 2
	}

	if i == 0 || tokens[i-1].Kind != TokIdent || functionModifiers[strings.ToLower(tokens[i-1].Value)] {
		return at
	}

	i--
	for i > 1 && tokens[i-1].Kind == TokDot && tokens[i-2].Kind == TokIdent {
		i -= 2
	}

	if !afterStatement(tokens, i) && !NewlineEndsStatement(src, tokens[i-1], tokens[i]) && !functionModifiers[strings.ToLower(tokens[i-1].Value)] {
		return at
	}

	return i
}

func afterStatement(tokens []Token, i int) bool {
	if i == 0 {
		return true
	}

	switch tokens[i-1].Kind {
	case TokLBrace, TokRBrace, TokSemicolon:
		return true
	default:
		return false
	}
}

// propertyType adds the type of `property models.User user;` or
// `property name="user" type="models.User";`, given the tokens after the word.
func propertyType(src string, tokens []Token, base int, add func(name string, start int)) {
	if name, offset, n := dottedType(src, tokens); n > 0 && n < len(tokens) && tokens[n].Kind == TokIdent && (n+1 == len(tokens) || tokens[n+1].Kind != TokEquals) {
		addType(name, base+offset, add)

		return
	}

	for i := 0; i+2 < len(tokens); i++ {
		switch tokens[i].Kind {
		case TokSemicolon, TokLBrace, TokRBrace:
			return
		case TokIdent:
			if strings.EqualFold(tokens[i].Value, "property") {
				return
			}

			// An ORM relationship names the entity in cfc: `fieldtype="many-to-one" cfc="User"`.
			if tokens[i+1].Kind != TokEquals || tokens[i+2].Kind != TokString {
				continue
			}

			switch {
			case identEq(tokens[i].Value, "type"):
				typeLiteral(&tokens[i+2], base, add)
			case identEq(tokens[i].Value, "cfc"):
				componentLiteral(&tokens[i+2], base, false, add)
			}
		default:
		}
	}
}

// closingParen is the index of the paren that closes the one tokens start
// with, or -1.
func closingParen(tokens []Token) int {
	if len(tokens) == 0 || tokens[0].Kind != TokLParen {
		return -1
	}

	depth := 0

	for i := range tokens {
		switch tokens[i].Kind {
		case TokLParen:
			depth++
		case TokRParen:
			depth--

			if depth == 0 {
				return i
			}
		default:
		}
	}

	return -1
}
