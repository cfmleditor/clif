// What the receiver of a call still being typed holds, read by finishing it.

package server

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/uri"
)

// receiverWhenFinished is what the expression before byte dot holds, by a parse
// of the document with the call there written out: `items[ i ].` is known only
// from a call on it, as is what a mock's or a matcher's `f( x ).` is, and in
// `expect( user.` the bracket still open hides the statement, and what follows
// it, from the parse.
//
// It parses the file, so it asks only where that can answer more than the text
// as it is did.
func (d *docCalls) receiverWhenFinished(dot int) resolve.Receiver {
	line := d.lines.LineOf(dot)

	start, ok := d.lines.Start(line)
	if !ok || dot < start {
		return resolve.Receiver{}
	}

	before := strings.TrimRight(d.content[start:dot], " \t")
	closers := closersOf(before, d.inScript(line, dot-start))

	if closers == "" && !endsValue(before) {
		return resolve.Receiver{}
	}

	at := dot + 1

	rest := at
	for rest < len(d.content) && lex.IsIdent(d.content[rest]) {
		rest++
	}

	after := d.content[rest:]
	call := resolve.AnyMethod

	if !strings.HasPrefix(strings.TrimLeft(after, " \t"), "(") {
		call += "()"
	}

	// The brackets left open may be closed on a later line.
	if found := d.receiverIn(d.content[:at]+call+after, line, at); found.Known() || closers == "" {
		return found
	}

	text, _, _ := strings.Cut(after, "\n")
	if strings.TrimSpace(text) != "" {
		return resolve.Receiver{}
	}

	return d.receiverIn(d.content[:at]+call+closers+after, line, at)
}

// endsValue reports whether text ends with an index, a call or a literal.
func endsValue(text string) bool {
	return text != "" && strings.IndexByte("])\"'", text[len(text)-1]) >= 0
}

func (d *docCalls) inScript(line, char int) bool {
	pr := d.s.parseResultOf(d.docURI)

	return pr != nil && pr.InScript(d.content, line, char)
}

// receiverIn is what the call written at byte at of content is made on.
func (d *docCalls) receiverIn(content string, line, at int) resolve.Receiver {
	call, pr := d.callIn(content, line, at)
	if call == nil {
		return resolve.Receiver{}
	}

	return d.s.getResolver().ReceiverOf(call, pr, filepath.Dir(d.file))
}

// callIn is the call whose name starts at byte at of content, and the parse of
// content it is from.
func (d *docCalls) callIn(content string, line, at int) (*parser.CallSite, *parser.ParseResult) {
	pr := d.s.getResolver().ParseFile(d.file, content, resolve.ParseSpec{Calls: true})
	calls := pr.Calls

	if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
		calls = pr.FuncCalls(scope.Start, scope.End)
	}

	return newScopeCalls(pr, calls).calls[at], pr
}

// calledAround is what the call around the cursor on line, which
// may not be closed yet: `svc.save( ` hides what follows it, and with it what
// svc holds, from the parse, so it is read with the call closed there.
//
// The caller holds the document's lock.
func (s *Server) calledAround(docURI uri.URI, content string, call *parser.SignatureCall, line int) callee {
	d, at := s.callsOf(docURI, content), call.NameStart
	if reached := d.calleeAt(at, true); reached.known() {
		return reached
	}

	end := len(content)
	if next, ok := d.lines.Start(line + 1); ok && next > 0 {
		end = next - 1
	}

	nameLine := d.lines.LineOf(max(at, 0))

	start, ok := d.lines.Start(nameLine)
	if !ok || d.file == "" || at < start || end < at+len(call.Name) || closersOf(content[at:end], true) == "" {
		return callee{}
	}

	written := content[:at+len(call.Name)] + "()"

	// The brackets open around it may be closed on a later line.
	for _, closers := range slices.Compact([]string{"", closersOf(content[start:at], d.inScript(nameLine, at-start))}) {
		found, pr := d.callIn(written+closers+content[end:], nameLine, at)
		if found == nil {
			continue
		}

		if reached := s.calleeOf(found, pr, filepath.Dir(d.file), true); reached.known() {
			return reached
		}
	}

	return callee{}
}

// closersOf is what closes the brackets, strings, `#` and tags that line, of
// script or of tags, leaves open: `#)` for `foo( "#a`, with the quote between.
// A `{` with nothing else open around it is a block's, closed further on.
func closersOf(line string, script bool) string {
	var open []byte // what closes each, outermost first

	top := func() byte {
		if len(open) == 0 {
			return 0
		}

		return open[len(open)-1]
	}

	for i := 0; i < len(line); i++ {
		c, last := line[i], top()
		doubled := i+1 < len(line) && line[i+1] == c

		switch {
		case last == '"' || last == '\'':
			switch {
			case (c == last || c == '#') && doubled:
				i++
			case c == last:
				open = open[:len(open)-1]
			case c == '#':
				open = append(open, c)
			}
		case !script && last == 0: // a page's text
			switch {
			case c == '#' && doubled:
				i++
			case c == '#':
				open = append(open, c)
			case c == '<' && i+1 < len(line) && lex.IsASCIILetter(line[i+1]):
				open = append(open, '>')
			}
		case c == '/' && doubled && last != '#' && last != '>':
			return "" // a comment
		case c == '"' || c == '\'':
			open = append(open, c)
		case c == '(':
			open = append(open, ')')
		case c == '[':
			open = append(open, ']')
		case c == '{':
			open = append(open, '}')
		case last != 0 && c == last:
			open = open[:len(open)-1]
		}
	}

	for len(open) > 0 && open[0] == '}' {
		open = open[1:]
	}

	var b strings.Builder
	for _, c := range slices.Backward(open) {
		b.WriteByte(c)
	}

	return b.String()
}
