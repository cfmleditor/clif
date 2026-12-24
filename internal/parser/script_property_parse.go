package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
)

// parsePropertyWord handles the word `property`. A declaration is followed by a
// name or a type; `for( property in x )`, `property == y` and `f( property )` are
// a variable, and reading them as a declaration swallowed everything up to the
// next semicolon.
func (p *scriptParser) parsePropertyWord(tok Token) {
	switch next := p.sc.PeekSkipComments(); {
	case startsPropertyDecl(next):
		p.parseProperty(tok)
	case next.Kind == TokLParen:
		p.recordBareCallAndChain(tok)
	default:
		p.checkAssignRef(tok)
	}
}

// parseProperty handles script-style property declarations:
//
//	property name="person" type="models.Person";
//	property string name;
//	property name;
func (p *scriptParser) parseProperty(startTok Token) {
	line := conv.Uint32(p.baseLine + int(startTok.Line))

	var name, typeName string

	attrs := make(map[string]string)

	// Collect tokens until semicolon or EOF
	var tokens []Token

	endTok := startTok
	inHash := false // between the hashes of an unquoted `default=#f()#`

	for inHash || len(tokens) == 0 || !p.propertyEnds(tokens[len(tokens)-1]) {
		tok := p.sc.NextSkipComments()
		if tok.Kind == TokEOF {
			break
		}

		endTok = tok
		if tok.Kind == TokSemicolon {
			break
		}

		// `default="#createUUID()#"`: a property's attribute is an expression,
		// and a call written in it is a call.
		if tok.Kind == TokString {
			p.scanInterpolation(tok)
		}

		// The same written without quotes, `default=#createUUID()#`, is the
		// hashes as tokens. A name met between them is the start of an
		// expression, which the argument scan reads whole.
		if tok.Kind == TokHash {
			inHash = !inHash
		} else if inHash && tok.Kind == TokIdent {
			p.scanNestedCall(tok)

			continue
		}

		tokens = append(tokens, tok)
	}

	// Check for attribute-style: property name="x" type="y" inject="z";
	// A flag WireBox reads by its presence (`inject delegate`) is recorded
	// with an empty value, and taken out of the positional form below.
	flags := 0

	var (
		nameTok    Token
		hasNameTok bool
	)

	for i, tok := range tokens {
		if tok.Kind != TokIdent {
			continue
		}

		if i+1 < len(tokens) && tokens[i+1].Kind == TokEquals {
			if i+2 < len(tokens) && (tokens[i+2].Kind == TokString || tokens[i+2].Kind == TokIdent || tokens[i+2].Kind == TokNumber) {
				val := propertyAttributeValue(tokens, i+2)
				key := strings.ToLower(tok.Value)
				attrs[key] = val

				if key == "name" {
					nameTok, hasNameTok = tokens[i+2], true
				}
			}

			continue
		}

		if key := strings.ToLower(tok.Value); propertyFlags[key] && (i > 0 || len(tokens) > 1) {
			if _, set := attrs[key]; !set {
				attrs[key] = ""
			}

			flags++
		}
	}

	name = attrs["name"]
	typeName = attrs["type"]

	// If no name= attribute, try positional: property [type] name [attrs...];
	if name == "" {
		var posType string

		posType, name, nameTok, hasNameTok = positionalPropertyName(tokens, flags)
		if posType != "" {
			typeName = posType
		}
	}

	if name == "" {
		return
	}

	if typeName != "" {
		attrs["type"] = typeName
	}

	p.properties = append(p.properties, p.buildPropertyDef(name, typeName, line, startTok, endTok, nameTok, hasNameTok, attrs))
}

// propertyEnds reports whether a property whose last token was last, written
// without its semicolon, ends before the next token: at the component's closing
// brace, or at a line break that no attribute follows. An attribute may stand
// on a line of its own, `type="string"` or a flag alone (`required`); anything
// else there is the next statement. Read on to the next semicolon, the property
// took the ones after it and the functions between with it.
func (p *scriptParser) propertyEnds(last Token) bool {
	next := p.sc.PeekSkipComments()
	if next.Kind == TokRBrace {
		return true
	}

	if !NewlineEndsStatement(p.sc.src, last, next) {
		return false
	}

	saved := p.sc.Save()
	defer p.sc.Restore(saved)

	p.sc.NextSkipComments()

	after := p.sc.PeekSkipComments()

	if after.Kind == TokEquals || after.Kind == TokSemicolon {
		return false
	}

	// The next property may have its name on the line below.
	return after.Line == next.Line || identEq(next.Value, "property")
}

func positionalPropertyName(tokens []Token, flags int) (typeName, name string, nameTok Token, hasNameTok bool) {
	type segment struct {
		text string
		tok  Token
	}

	segs := make([]segment, 0, 2)

	for i := 0; i < len(tokens); {
		tok := tokens[i]
		if tok.Kind != TokIdent {
			break
		}

		if i+1 < len(tokens) && tokens[i+1].Kind == TokEquals {
			break
		}

		if flags > 0 && propertyFlags[strings.ToLower(tok.Value)] {
			break
		}

		seg := segment{text: tok.Value, tok: tok}
		i++

		// Join dotted type or scoped property names (`models.User`, `variables.displays`).
		if i+1 < len(tokens) && tokens[i].Kind == TokDot && tokens[i+1].Kind == TokIdent {
			var b strings.Builder
			b.WriteString(seg.text)

			for i+1 < len(tokens) && tokens[i].Kind == TokDot && tokens[i+1].Kind == TokIdent {
				b.WriteByte('.')
				b.WriteString(tokens[i+1].Value)
				i += 2
			}

			seg.text = b.String()
		}

		segs = append(segs, seg)
	}

	switch len(segs) {
	case 1:
		return "", segs[0].text, segs[0].tok, true
	case 2:
		return segs[0].text, segs[1].text, segs[1].tok, true
	default:
		return "", "", Token{}, false
	}
}

func (p *scriptParser) buildPropertyDef(name, typeName string, line uint32, startTok, endTok, nameTok Token, hasNameTok bool, attrs map[string]string) propertyDef {
	col := p.ensureExtras().cols.prefix(p.sc.src, startTok.Offset)
	endLine := conv.Uint32(p.baseLine + int(endTok.Line))
	endCol := p.ensureExtras().cols.prefix(p.sc.src, endTok.Offset+len(endTok.Value))

	var nameLine, nameCol, nameEndCol uint32

	if hasNameTok {
		off := nameTok.Offset
		if nameTok.Kind == TokString && len(nameTok.Value) >= 2 && (nameTok.Value[0] == '"' || nameTok.Value[0] == '\'') {
			off++
		}

		nameLine, nameCol, nameEndCol = p.ensureExtras().cols.nameRange(p.sc.src, off, p.baseLine+int(nameTok.Line), name)
	}

	return propertyDef{
		name:       name,
		typeName:   typeName,
		line:       line,
		col:        col,
		endLine:    endLine,
		endCol:     endCol,
		nameLine:   nameLine,
		nameCol:    nameCol,
		nameEndCol: nameEndCol,
		attrs:      attrs,
	}
}
