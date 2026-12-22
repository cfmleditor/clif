package lint

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/cfmleditor/clif/internal/language"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

// checkParseError reports CFML the grammar cannot parse, in tags and in
// CFScript. The grammar reads a page's HTML too, which the engine never does:
// `if(c<n.length)` in a JavaScript template, or a tag whose name an expression
// writes, fails the grammar in a page that runs. So a page that fails is
// parsed again with its HTML blanked, and only what fails then is reported.
func checkParseError(fc *FileContext) []report.Issue {
	tree := fc.Tree()
	if tree == nil {
		return nil
	}

	errs := parseErrorOffsets(tree, fc.Content)

	// A stray control character is the usual cause of an error the grammar
	// places far from it (a NUL in a JavaScript string fails the <script>
	// that holds it), so such a file keeps the error whatever it is in.
	if len(errs) > 0 && !fc.IsScript() && lex.StrayControlHint(fc.Content) == "" {
		if again := language.Parse(language.CFML, []byte(blankHTML(fc)), nil); again != nil {
			defer again.Close()

			tree, errs = again, parseErrorOffsets(again, fc.Content)
		}
	}

	// Tree has already parsed a .cfs file as CFScript.
	if !strings.EqualFold(filepath.Ext(fc.Path), ".cfs") {
		errs = append(errs, scriptErrorOffsets(tree, fc.Content)...)
	}

	if len(errs) == 0 {
		return nil
	}

	slices.Sort(errs)

	// Read only now, so a clean file never pays for the scan.
	msg := "Unable to parse CFML syntax."
	if hint := lex.StrayControlHint(fc.Content); hint != "" {
		msg = "Unable to parse CFML syntax: " + hint + "."
	}

	out := make([]report.Issue, 0, len(errs))
	for _, off := range slices.Compact(errs) {
		out = append(out, fc.IssueAt(off, msg, ""))
	}

	return out
}

// scriptErrorOffsets is where each error starts in the CFScript in tree, which
// the CFML grammar holds as plain text: a <cfscript> body, a script component.
func scriptErrorOffsets(tree *sitter.Tree, content []byte) []int {
	var out []int

	for _, inj := range language.FindInjections(tree, content) {
		if language.GrammarForLanguage(inj.Language) != language.CFScript {
			continue
		}

		start, end := int(inj.Node.StartByte()), int(inj.Node.EndByte())
		if start < 0 || start > end || end > len(content) {
			continue
		}

		script := content[start:end]

		sub := language.Parse(language.CFScript, script, nil)
		if sub == nil {
			continue
		}

		for _, off := range parseErrorOffsets(sub, script) {
			out = append(out, start+off)
		}

		sub.Close()
	}

	return out
}

// parseErrorOffsets is where each error in tree starts, in order.
func parseErrorOffsets(tree *sitter.Tree, content []byte) []int {
	root := tree.RootNode()
	if root == nil || !root.HasError() {
		return nil
	}

	var (
		out  []int
		walk func(n *sitter.Node)
	)

	walk = func(n *sitter.Node) {
		if n.IsError() || n.IsMissing() {
			// ColdFusion accepts a closing </cfsetting> tag even though it is
			// self-closing in the grammar; skip that false positive.
			start, end := int(n.StartByte()), int(n.EndByte())
			if start >= 0 && end <= len(content) && strings.EqualFold(strings.TrimSpace(string(content[start:end])), "</cfsetting>") {
				return
			}

			out = append(out, start)

			return
		}

		if !n.HasError() {
			return
		}

		for i := range n.ChildCount() {
			if child := n.Child(i); child != nil {
				walk(child)
			}
		}
	}

	walk(root)

	return out
}

// blankHTML is a tag file's text with everything but its CFML blanked, offsets
// and line breaks kept. What stays is the CF tags with their cfscript bodies,
// the custom tags of an imported prefix, the comments, and the #...# where the
// engine evaluates them.
func blankHTML(fc *FileContext) string {
	src := fc.Text()
	b := []byte(src)
	spans := parser.OutputSpans(src)
	prefixes := importedTagPrefixes(fc, src)
	start, inScript := 0, false

	for _, tag := range fc.Tags() {
		if !inScript {
			blankHTMLBetween(b, src, start, tag.Start, spans, prefixes)
		}

		inScript = tag.Name == "cfscript" && !tag.Close
		start = tag.End
	}

	if !inScript {
		blankHTMLBetween(b, src, start, len(src), spans, prefixes)
	}

	return string(b)
}

// blankHTMLBetween blanks the HTML in src[from:to], text with no CF tag in it.
func blankHTMLBetween(b []byte, src string, from, to int, spans [][2]int, prefixes map[string]bool) {
	src = src[:to]
	closes := true // false once a # has no partner before the next CF tag

	for i := from; i < to; {
		switch {
		case strings.HasPrefix(src[i:], "<!---"):
			i = parser.SkipCFMLComment(src, i)

			continue
		case src[i] == '<':
			if end := prefixedTagEnd(src, i, prefixes); end > i {
				i = end

				continue
			}
		case strings.HasPrefix(src[i:], "##"):
			b[i], b[i+1] = ' ', ' '
			i += 2

			continue
		case src[i] == '#' && closes && evaluatedAt(spans, i):
			end := hashExprEnd(src, i+1)
			if end < 0 {
				closes = false
				i++ // left in place, for the grammar to refuse
			} else {
				i = end + 1
			}

			continue
		default:
		}

		if src[i] != '\n' && src[i] != '\r' {
			b[i] = ' '
		}

		i++
	}
}

// evaluatedAt reports whether off is in one of spans, which are in order.
func evaluatedAt(spans [][2]int, off int) bool {
	i := sort.Search(len(spans), func(i int) bool { return spans[i][1] > off })

	return i < len(spans) && spans[i][0] <= off
}

// prefixedTagEnd is the end of the custom tag at src[i] (`<x:tag …>`,
// `</x:tag>`) when prefixes has its prefix, or -1.
func prefixedTagEnd(src string, i int, prefixes map[string]bool) int {
	if len(prefixes) == 0 {
		return -1
	}

	j := i + 1
	if j < len(src) && src[j] == '/' {
		j++
	}

	k := j
	for k < len(src) && lex.IsWord(src[k]) {
		k++
	}

	if k == j || k >= len(src) || src[k] != ':' || !prefixes[strings.ToLower(src[j:k])] {
		return -1
	}

	return tagCloseOffset(src, k)
}
