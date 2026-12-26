// What the receiver of a call still being typed holds, read by finishing it.

package server

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/resolve"
)

// receiverWhenFinished is what the expression before byte dot holds, by a parse
// of the document with the call there written out: `items[ i ].` is known only
// from a call on it, as is what a mock's or a matcher's `f( x ).` is, and in
// `expect( user.` the bracket still open hides the statement, and what follows
// it, from the parse.
//
// It parses the file, so it asks only where that can answer more than the text
// as it is did.
func (d *docCalls) receiverWhenFinished(dot int) []string {
	line := d.lines.LineOf(dot)

	start, ok := d.lines.Start(line)
	if !ok || dot < start {
		return nil
	}

	before := strings.TrimRight(d.content[start:dot], " \t")
	closers := closersOf(before, d.inScript(line, dot-start))

	if closers == "" && !strings.HasSuffix(before, "]") && !strings.HasSuffix(before, ")") {
		return nil
	}

	at := dot + 1

	rest := at
	for rest < len(d.content) && lex.IsIdent(d.content[rest]) {
		rest++
	}

	after := d.content[rest:]
	call := "clifCompletionProbe"

	if !strings.HasPrefix(strings.TrimLeft(after, " \t"), "(") {
		call += "()"
	}

	// The brackets left open may be closed on a later line.
	if files := d.receiverIn(d.content[:at]+call+after, line, at); len(files) > 0 || closers == "" {
		return files
	}

	text, _, _ := strings.Cut(after, "\n")
	if strings.TrimSpace(text) != "" {
		return nil
	}

	return d.receiverIn(d.content[:at]+call+closers+after, line, at)
}

func (d *docCalls) inScript(line, char int) bool {
	pr := d.s.parseResultOf(d.docURI)

	return pr != nil && pr.InScript(d.content, line, char)
}

// receiverIn is what the call written at byte at of content is made on.
func (d *docCalls) receiverIn(content string, line, at int) []string {
	r := d.s.getResolver()
	pr := r.ParseFile(d.file, content, resolve.ParseSpec{Calls: true})
	calls := pr.Calls

	if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
		calls = pr.FuncCalls(scope.Start, scope.End)
	}

	call := newScopeCalls(pr, calls).calls[at]
	if call == nil {
		return nil
	}

	return r.ReceiverOf(call, pr, filepath.Dir(d.file))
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
