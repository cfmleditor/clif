package parser

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// PassedArgument is where a call passes an argument by its name.
type PassedArgument struct {
	// At are the byte offsets where the call itself names it.
	At []int
	// Collection is the byte range of the variable the call passes its
	// arguments in, `args` of `argumentCollection=args`, when it names one: its
	// keys are arguments too. Empty for none.
	Collection [2]int
}

// ArgumentPassed finds where the call of a function, whose name ends at byte
// end of content, passes the argument name by its name: in the argument list
// of `save( title=1 )`, `new Kid( title=1 )` and `o[ "save" ]( title=1 )`, the
// struct of `invoke( o, "save", { title: 1 } )`, or the attributes of a
// `<cfinvoke method="save">` and its `<cfinvokeargument>`s.
func ArgumentPassed(content string, end int, name string) PassedArgument {
	var out PassedArgument

	if end < 0 || end >= len(content) {
		return out
	}

	at := end

	quoted := content[at] == '"' || content[at] == '\''
	if quoted {
		at++
	}

	at = lex.SkipSpace(content, at)
	if quoted && at < len(content) && content[at] == ']' {
		at = lex.SkipSpace(content, at+1)
	}

	switch {
	case at == len(content):
	case content[at] == '(':
		out.list(content, at, name)
	case quoted && content[at] == ',':
		out.collection(content, at+1, name)
	default:
		out.invokeTag(content, end, name)
	}

	return out
}

// list adds what the argument list that opens at byte open passes.
func (p *PassedArgument) list(content string, open int, name string) {
	eachNamed(content[open:], func(label string, at, value int) {
		switch {
		case strings.EqualFold(label, name):
			p.At = append(p.At, open+at)
		case strings.EqualFold(label, "argumentCollection"):
			p.collection(content, open+value, name)
		}
	})
}

// collection adds what the struct written at byte at holds: a literal's key,
// or the variable it is, bare or in a `"#...#"`.
func (p *PassedArgument) collection(content string, at int, name string) {
	at = lex.SkipSpace(content, at)
	if at < len(content) && (content[at] == '"' || content[at] == '\'') {
		at++
	}

	if at < len(content) && content[at] == '#' {
		at = lex.SkipSpace(content, at+1)
	}

	if at == len(content) {
		return
	}

	if content[at] == '{' || content[at] == '[' {
		if key := LiteralKey(content[at:], name); key >= 0 {
			p.At = append(p.At, at+key)
		}

		return
	}

	end := at
	for end < len(content) && (lex.IsIdent(content[end]) || content[end] == '.') {
		end++
	}

	// The variable is the whole of the value, not `args.merge( … )`.
	if after := lex.SkipSpace(content, end); end > at && after < len(content) && strings.IndexByte(",)#", content[after]) >= 0 {
		p.Collection = [2]int{at, end}
	}
}

// LiteralKey is where the struct literal text begins with has the key name, or
// -1.
func LiteralKey(text, name string) int {
	key := -1

	eachNamed(text, func(label string, at, _ int) {
		if key < 0 && strings.EqualFold(label, name) {
			key = at
		}
	})

	return key
}

// eachNamed calls f with each label of the bracketed list text begins with,
// `title` of `( title=1 )`, `{ title: 1 }` or `{ "title": 1 }`, where it
// stands, inside its quotes, and where its value starts.
func eachNamed(text string, f func(label string, at, value int)) {
	var (
		sc     = NewScanner(text)
		depth  int
		label  string // all that is read of an item, when it may be a label
		at     int
		starts bool // whether an item may start here
	)

	for {
		t := sc.NextSkipComments()

		if label != "" && ((t.Kind == TokEquals && (t.Offset+1 >= len(text) || text[t.Offset+1] != '=' && text[t.Offset+1] != '>')) ||
			(t.Kind == TokColon && (t.Offset+1 >= len(text) || text[t.Offset+1] != ':'))) {
			f(label, at, t.Offset+1)
		}

		label = ""

		if starts {
			switch {
			case t.Kind == TokIdent:
				label, at = t.Value, t.Offset
			case t.Kind == TokString && len(t.Value) > 2:
				label, at = t.Value[1:len(t.Value)-1], t.Offset+1
			}
		}

		starts = false

		switch t.Kind {
		case TokEOF:
			return
		case TokLParen, TokLBracket, TokLBrace:
			depth++
			starts = depth == 1
		case TokRParen, TokRBracket, TokRBrace:
			depth--
		case TokComma:
			starts = depth == 1
		default:
		}

		if depth <= 0 {
			return
		}
	}
}

// invokeAttributes are the attributes of <cfinvoke> that are its own, and pass
// no argument.
var invokeAttributes = []string{
	"component", "method", "returnvariable", "username", "password", "webservice", "timeout", "wsversion", "refreshwsdl",
	"wsdl2javaargs", "serviceport", "proxyserver", "proxyport", "proxyuser", "proxypassword",
}

// maxInvokeTag bounds how far back the start of a <cfinvoke> is looked for.
const maxInvokeTag = 4096

// invokeTagStart is where the last <cfinvoke> to open before byte within does,
// or -1.
func invokeTagStart(content string, within int) int {
	for at := within; ; {
		at = strings.LastIndexByte(content[max(within-maxInvokeTag, 0):at], '<')
		if at < 0 {
			return -1
		}

		at += max(within-maxInvokeTag, 0)
		if lex.HasPrefixFold(content[at:], "<cfinvoke") {
			return at
		}
	}
}

// invokeTag adds what the <cfinvoke> that holds byte within passes.
func (p *PassedArgument) invokeTag(content string, within int, name string) {
	start := invokeTagStart(content, within)
	if start < 0 {
		return
	}

	attrs := newAttrScanner(content[start:], cfAttrs)
	for a, ok := attrs.next(); ok; a, ok = attrs.next() {
		if a.valEnd <= a.valStart {
			continue
		}

		switch label := content[start+a.nameStart : start+a.nameEnd]; {
		case strings.EqualFold(label, "argumentCollection"):
			p.collection(content, start+a.valStart, name)
		case strings.EqualFold(label, name) && !slices.Contains(invokeAttributes, strings.ToLower(label)):
			p.At = append(p.At, start+a.nameStart)
		}
	}

	end := start + attrs.gt
	if attrs.gt == 0 || end <= within {
		p.At, p.Collection = nil, [2]int{} // a tag before the call

		return
	}

	if strings.HasSuffix(content[start:end], "/>") {
		return
	}

	shut := lex.IndexFold(content[end:], "</cfinvoke")
	if shut < 0 {
		return
	}

	var at []int

	for _, child := range CFTags(content[end : end+shut]) {
		if child.Close {
			continue
		}

		if child.Name == "cfinvoke" {
			return // the closing tag is that one's
		}

		if child.Name == "cfinvokeargument" {
			from := end + child.Start

			attrs := newAttrScanner(content[from:], cfAttrs)
			for a, ok := attrs.next(); ok; a, ok = attrs.next() {
				if strings.EqualFold(content[from+a.nameStart:from+a.nameEnd], "name") && strings.EqualFold(content[from+a.valStart:from+a.valEnd], name) {
					at = append(at, from+a.valStart)
				}
			}
		}
	}

	p.At = append(p.At, at...)
}

// KeyWritten finds where content gives the struct variable at uses the key
// name: `s.name =`, `s[ "name" ] =`, or a key of a literal it is given. Only
// what stands before byte before counts.
func KeyWritten(content string, uses []VarOccurrence, name string, before int) []int {
	var out []int

	for _, use := range uses {
		if use.Start >= before {
			continue
		}

		if open := assignedLiteral(content, use.End); open >= 0 {
			if key := LiteralKey(content[open:], name); key >= 0 {
				out = append(out, open+key)
			}

			continue
		}

		key, from, end := memberAt(content, use.End)
		if !strings.EqualFold(key, name) || !AssignedAt(content, end) {
			continue
		}

		at := lex.SkipSpace(content, from+1)
		if content[from] == '[' {
			at++ // its quote
		}

		out = append(out, at)
	}

	return out
}

// AssignedAt reports whether what ends at byte end of content is given a value
// there, `=` and not `==`.
func AssignedAt(content string, end int) bool {
	rest := content[lex.SkipSpace(content, end):]

	return strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==")
}
