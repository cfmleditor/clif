package refs

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// Calls that name their method in an attribute or a string: <cfinvoke
// component="A" method="save"> and invoke( o, "save" ). The parse records
// neither as a call, so a method used only this way was counted as not used.
// One whose method is computed (`method="get#x#"`) names no function to find.

// addCallsByName adds the calls by name of the names searched for to calls, in
// the order they stand.
func (m *matcher) addCallsByName() {
	if lex.IndexFold(m.content, "invoke") < 0 {
		return
	}

	b := byName{m: m, lines: parser.NewLineTable(m.content)}

	for _, r := range parser.ClassifyRegions(m.content) {
		switch r.Kind {
		case parser.RegionScript:
			b.code(r.Text, r.Offset)
		case parser.RegionTag:
			for _, tag := range parser.CFTags(r.Text) {
				switch {
				case tag.Close:
				case tag.Name == "cfinvoke":
					b.tag(&tag, r.Offset+tag.Start)
				default:
					b.code(tag.Text(), r.Offset+tag.Start)
				}
			}
		case parser.RegionSkip:
		}
	}

	if len(b.calls) == 0 {
		return
	}

	m.byName = make(map[uint32]bool, len(b.calls))
	for i := range b.calls {
		m.byName[b.calls[i].StartByte] = true
	}

	m.calls = append(slices.Clone(m.calls), b.calls...)

	slices.SortStableFunc(m.calls, func(x, y parser.CallSite) int { return int(x.Line) - int(y.Line) })
}

// byName collects the calls by name of one file.
type byName struct {
	m     *matcher
	lines parser.LineTable
	calls []parser.CallSite
}

// add records a call of name, which stands at the offset at, on target: a
// component's path or, with isPath false, an expression. "" is the page itself.
func (b *byName) add(name, target string, isPath bool, at int) {
	if !slices.ContainsFunc(b.m.names, func(n string) bool { return strings.EqualFold(n, name) }) {
		return
	}

	line := b.lines.LineOf(at)
	call := parser.CallSite{
		FuncName: name, Line: conv.Uint32(line), Caller: b.m.pr.FuncScopeAt(line).Name,
		StartByte: conv.Uint32(at), EndByte: conv.Uint32(at + len(name)), HasSpan: true,
	}

	if isPath {
		call.Component = target
	} else {
		call.Variable = target
	}

	call.Resolved = target != ""

	b.calls = append(b.calls, call)
}

// tag reads a <cfinvoke>, which starts at the offset start.
func (b *byName) tag(tag *parser.CFTag, start int) {
	method, _ := tag.Attr("method")
	component, _ := tag.Attr("component")

	name := strings.TrimSpace(method)
	if name == "" {
		return
	}

	target := strings.TrimSpace(component)
	isPath := !strings.Contains(target, "#")

	if !isPath {
		target = strings.TrimSpace(strings.Trim(target, "#"))
	}

	text := tag.Text()

	for from := 0; ; {
		i := lex.IndexFold(text[from:], name)
		if i < 0 {
			return
		}

		at := from + i
		if isMethodAttr(strings.TrimRight(text[:at], "\"' \t\r\n")) {
			b.add(name, target, isPath, start+at)

			return
		}

		from = at + 1
	}
}

// code reads the invoke( o, "name" ) calls of script, or of a tag's
// expressions. base is where text stands in the file.
func (b *byName) code(text string, base int) {
	if lex.IndexFold(text, "invoke") < 0 {
		return
	}

	sc := parser.NewSourceScanner(text)

	var prev parser.Token

	for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; {
		next := sc.NextSkipComments()

		if t.Kind == parser.TokIdent && strings.EqualFold(t.Value, "invoke") && prev.Kind != parser.TokDot && next.Kind == parser.TokLParen {
			prev, t = b.invoke(sc, text, base)

			continue
		}

		prev, t = t, next
	}
}

// invoke reads the arguments of an invoke( as far as the method, and returns
// the last two tokens read.
func (b *byName) invoke(sc *parser.Scanner, text string, base int) (prev, t parser.Token) {
	first := sc.NextSkipComments()
	depth := 0

	for prev, t = first, first; ; prev, t = t, sc.NextSkipComments() {
		switch t.Kind {
		case parser.TokEOF:
			return prev, t
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth--

			if depth < 0 {
				return prev, t
			}
		case parser.TokComma:
			if depth > 0 {
				continue
			}

			target := strings.TrimSpace(text[first.Offset:t.Offset])

			method := sc.NextSkipComments()
			if name, ok := literal(method); ok {
				path, isPath := literal(first)
				if isPath && len(first.Value) == len(target) {
					target = path
				} else {
					isPath = false
				}

				b.add(name, target, isPath, base+method.Offset+1)
			}

			return t, method
		default:
		}
	}
}

// literal is the text of a string token that computes nothing.
func literal(t parser.Token) (string, bool) {
	if t.Kind != parser.TokString || len(t.Value) < 2 || strings.Contains(t.Value, "#") {
		return "", false
	}

	return t.Value[1 : len(t.Value)-1], true
}
