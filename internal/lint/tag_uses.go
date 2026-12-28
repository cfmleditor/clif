package lint

import (
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

// tagUse is a CF tag as any of its three spellings writes it: `<cfcookie
// name="a">`, `cfcookie(name="a")` or the statement `cookie name="a";`.
type tagUse struct {
	Name  string // with its cf, lowercased
	Start int
	tag   *parser.CFTag
	attrs map[string]string // of a script spelling, as Attr gives them
	call  bool
}

// Attr is the value of the attribute called name, as a tag would write it: an
// expression a script gives stands between #...#.
func (t *tagUse) Attr(name string) (string, bool) {
	if t.tag != nil {
		return t.tag.Attr(name)
	}

	v, ok := t.attrs[name]

	return v, ok
}

// statementTags are the tags whose statement form the rules read.
var statementTags = map[string]bool{
	"content": true, "cookie": true, "directory": true, "execute": true, "file": true,
	"ftp": true, "http": true, "ldap": true, "location": true, "mail": true, "module": true,
}

// tagUses are the uses of the tags called names, in any spelling.
func tagUses(fc *FileContext, names ...string) []tagUse {
	wanted := make(map[string]bool, len(names))
	for _, n := range names {
		wanted[n] = true
	}

	var out []tagUse

	tags := fc.Tags()
	for i := range tags {
		if !tags[i].Close && wanted[tags[i].Name] {
			out = append(out, tagUse{Name: tags[i].Name, Start: tags[i].Start, tag: &tags[i]})
		}
	}

	for _, u := range fc.scriptTagUses() {
		if wanted[u.Name] {
			out = append(out, u)
		}
	}

	return out
}

// scriptTagUses are the tags the file's script writes, as calls or statements.
func (fc *FileContext) scriptTagUses() []tagUse {
	fc.tagUsesOnce.Do(func() {
		for _, c := range fc.CodeCalls() {
			low := strings.ToLower(c.Name)
			if c.IsMember || !strings.HasPrefix(low, "cf") {
				continue
			}

			if _, ok := docs.LookupTag(low); !ok {
				continue
			}

			attrs := map[string]string{}

			for _, arg := range splitArgs(c.ArgsText) {
				if k, v, ok := splitNamedArg(arg); ok {
					attrs[strings.ToLower(k)] = asTagValue(v)
				}
			}

			fc.tagUses = append(fc.tagUses, tagUse{Name: low, Start: c.Offset, attrs: attrs, call: true})
		}

		for _, r := range fc.Regions() {
			if r.Kind == parser.RegionScript {
				fc.tagUses = append(fc.tagUses, tagStatements(r)...)
			}
		}
	})

	return fc.tagUses
}

// asTagValue is a script expression as the value of a tag's attribute.
func asTagValue(expr string) string {
	expr = strings.TrimSpace(expr)

	sc := parser.NewSourceScanner(expr)
	if tok := nextCode(sc); nextCode(sc).Kind == parser.TokEOF {
		switch {
		case tok.Kind == parser.TokString:
			return unquoteCFMLString(tok.Value)
		case tok.Kind == parser.TokNumber, tok.Kind == parser.TokIdent && isLiteralWord(strings.ToLower(tok.Value)):
			return tok.Value
		}
	}

	return "#" + expr + "#"
}

// tagStatements reads the script tag statements of r: a word at the start of a
// statement that names a tag, followed by `attribute=`.
func tagStatements(r parser.Region) []tagUse {
	var out []tagUse

	sc := parser.NewSourceScanner(r.Text)
	prev := parser.Token{Kind: parser.TokEOF}

	for {
		tok := nextCode(sc)
		if tok.Kind == parser.TokEOF {
			return out
		}

		starts := false

		switch prev.Kind {
		case parser.TokEOF, parser.TokSemicolon, parser.TokLBrace, parser.TokRBrace, parser.TokRParen:
			starts = tok.Kind == parser.TokIdent
		default:
		}

		prev = tok

		if !starts || !statementTags[strings.ToLower(tok.Value)] {
			continue
		}

		if attrs, last := statementAttrs(sc, r.Text); attrs != nil {
			out = append(out, tagUse{Name: "cf" + strings.ToLower(tok.Value), Start: r.Offset + tok.Offset, attrs: attrs})
			prev = last
		}
	}
}

// statementAttrs reads `name=value name=value` up to the end of a statement or
// the brace of its body, and returns the token it stopped at. nil, with sc
// where it was, when no attribute is there.
func statementAttrs(sc *parser.Scanner, text string) (map[string]string, parser.Token) {
	var (
		attrs map[string]string
		name  string
		from  int
		read  int // tokens of the value so far
		depth nestingDepth
		prev  parser.Token
	)

	put := func(end int) {
		if name != "" {
			attrs[name] = asTagValue(text[from:end])
		}
	}

	for {
		before := sc.Save()
		tok := nextCode(sc)

		// The end of the text ends it inside a bracket too: `http url=f( x;`,
		// half typed, never closes one.
		if tok.Kind == parser.TokEOF || depth.atTop() {
			ends := false

			switch tok.Kind {
			case parser.TokEOF, parser.TokSemicolon, parser.TokRBrace:
				ends = true
			case parser.TokLBrace:
				ends = read > 0
			case parser.TokIdent:
				if prev.Kind != parser.TokDot && consumeAttrEquals(sc) {
					if attrs == nil {
						attrs = map[string]string{}
					}

					put(tok.Offset)

					name, read, prev = strings.ToLower(tok.Value), 0, parser.Token{}
					from = peekCode(sc).Offset

					continue
				}

				// With no semicolon, a word on a line of its own after a
				// whole value is the next statement.
				if name != "" && endsOperand(prev.Kind) && strings.Contains(text[prev.Offset+len(prev.Value):tok.Offset], "\n") {
					sc.Restore(before)
					put(tok.Offset)

					return attrs, parser.Token{Kind: parser.TokSemicolon}
				}
			default:
			}

			if ends || attrs == nil {
				if attrs == nil {
					sc.Restore(before)

					return nil, tok
				}

				put(min(tok.Offset, len(text)))

				return attrs, tok
			}
		}

		depth.update(tok.Kind)

		read++
		prev = tok
	}
}

func endsOperand(kind parser.TokenKind) bool {
	switch kind {
	case parser.TokString, parser.TokNumber, parser.TokIdent, parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
		return true
	default:
		return false
	}
}

// consumeAttrEquals steps over the `=` after an attribute's name, not over a
// `==`.
func consumeAttrEquals(sc *parser.Scanner) bool {
	if peekCode(sc).Kind != parser.TokEquals {
		return false
	}

	return consumeNamedArgSep(sc)
}

// untrustedCalls reports each call of a function in names whose arguments read
// untrusted input outside safeWrappers.
func untrustedCalls(fc *FileContext, names, safeWrappers []string, kind taintSinkKind, msg func(name, ref string) string) []report.Issue {
	var out []report.Issue

	forEachCodeCall(fc, false, func(name string, offset int, argsText string, _ bool) {
		low := strings.ToLower(name)
		for _, want := range names {
			if low != want {
				continue
			}

			masked := maskSafeWrapperCalls(codeOfExpr(argsText), safeWrappers)
			if ref := findTaintedRef(fc, offset, masked, kind); ref != "" {
				out = append(out, fc.IssueAt(offset, msg(low, ref), ref))
			}
		}
	})

	return out
}

// sqlOperand is one part of a query's SQL as code gives it: the parts are
// joined by &.
type sqlOperand struct {
	text    string
	offset  int
	literal bool // a string, its quotes included
}

// sqlOperands are the parts of the SQL that call, a queryExecute or a setSQL,
// is given, first or as `sql=`.
func sqlOperands(call *CodeCall) []sqlOperand {
	var (
		first string
		at    int
		from  int
		index int
		depth nestingDepth
		args  = call.ArgsText
		sc    = parser.NewSourceScanner(args)
	)

	for {
		tok := nextCode(sc)
		if tok.Kind == parser.TokEOF || tok.Kind == parser.TokComma && depth.atTop() {
			end := min(tok.Offset, len(args))
			arg := strings.TrimRight(args[from:end], " \t\r\n")

			key, val, named := splitNamedArg(arg[codeStart(arg):])

			switch {
			case named && strings.EqualFold(key, "sql"):
				return splitConcat(val, call.ArgsStart+from+len(arg)-len(val))
			case !named && index == 0:
				first, at = arg, from
			}

			if tok.Kind == parser.TokEOF {
				return splitConcat(first, call.ArgsStart+at)
			}

			from = end + 1
			index++
		}

		depth.update(tok.Kind)
	}
}

// splitConcat splits expr, at offset in the file, at each & between its parts.
func splitConcat(expr string, offset int) []sqlOperand {
	var (
		out   []sqlOperand
		depth nestingDepth
		from  = 0
		sc    = parser.NewSourceScanner(expr)
	)

	add := func(end int) {
		part := strings.TrimSpace(expr[from:end])
		if part == "" {
			return
		}

		at := from + strings.Index(expr[from:end], part)
		one := parser.NewSourceScanner(part)
		first := nextCode(one)

		switch {
		case first.Kind == parser.TokString && nextCode(one).Kind == parser.TokEOF:
			out = append(out, sqlOperand{text: part, offset: offset + at, literal: true})
		case part[0] == '(' && parser.ClosingParen(part, 0) == len(part)-1:
			out = append(out, splitConcat(part[1:len(part)-1], offset+at+1)...)
		default:
			out = append(out, sqlOperand{text: part, offset: offset + at})
		}
	}

	for {
		tok := nextCode(sc)
		if tok.Kind == parser.TokEOF {
			add(len(expr))

			return out
		}

		if tok.Kind == parser.TokAmpersand && depth.atTop() {
			add(tok.Offset)

			from = tok.Offset + len(tok.Value)
		}

		depth.update(tok.Kind)
	}
}
