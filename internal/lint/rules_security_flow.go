package lint

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/language"
	"github.com/cfmleditor/clif/internal/parser"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// byteSpan is a half-open range of offsets into a file.
type byteSpan struct{ from, to int }

// conditionalSpans are the parts of a file that may not run when execution
// passes them: branch, loop, try and closure bodies, and whatever the grammar
// could not parse. They come from the syntax tree, so braceless bodies and
// code written without semicolons are read as the language reads them.
type conditionalSpans []byteSpan

func (s conditionalSpans) contains(at int) bool {
	for _, span := range s {
		if at >= span.from && at < span.to {
			return true
		}
	}

	return false
}

func findConditionalSpans(fc *FileContext) conditionalSpans {
	// Without a tree nothing is known to run.
	everything := conditionalSpans{{0, len(fc.Content)}}

	var out conditionalSpans

	if isWholeScript(fc) {
		tree := language.Parse(language.CFScript, fc.Content, nil)
		if tree == nil {
			return everything
		}
		defer tree.Close()

		scriptSpans(tree.RootNode(), fc.Content, 0, false, &out)

		return out
	}

	tree := fc.Tree()
	if tree == nil {
		return everything
	}

	tagSpans(tree.RootNode(), fc.Content, false, &out)

	return out
}

// isWholeScript reports whether the parser reads the whole file as CFScript.
// The CFML grammar reads such a file as text when anything comes before
// `component` (an annotation, a `#!` line, an include), so it is parsed with
// the CFScript grammar instead.
func isWholeScript(fc *FileContext) bool {
	if strings.EqualFold(filepath.Ext(fc.Path), ".cfs") {
		return true
	}

	regions := fc.Regions()

	return len(regions) > 0 && regions[0].Kind == parser.RegionScript &&
		regions[0].Offset == 0 && len(regions[0].Text) == len(fc.Content)
}

// loopsOverRows reports whether the script tag statement at n is an output or
// mail block with a query or group, which runs once a row.
func loopsOverRows(n *sitter.Node, name string, src []byte) bool {
	switch name {
	case "output", "cfoutput", "mail", "cfmail":
	default:
		return false
	}

	var named func(*sitter.Node) bool

	named = func(c *sitter.Node) bool {
		switch c.Kind() {
		case "statement_block":
			return false
		case "assignment_expression":
			if left := c.ChildByFieldName("left"); left != nil {
				attr := left.Utf8Text(src)
				if strings.EqualFold(attr, "query") || strings.EqualFold(attr, "group") {
					return true
				}
			}
		}

		for i := range c.ChildCount() {
			if named(c.Child(i)) {
				return true
			}
		}

		return false
	}

	return named(n)
}

func addSpan(out *conditionalSpans, n *sitter.Node, base int) {
	if n != nil {
		*out = append(*out, byteSpan{base + int(n.StartByte()), base + int(n.EndByte())})
	}
}

var conditionalTags = map[string]bool{
	"cfif": true, "cfloop": true, "cfwhile": true, "cfswitch": true,
	"cfcase": true, "cfdefaultcase": true, "cftry": true, "cfcatch": true,
	"cfthread": true,
}

// tagSpans walks a CFML tree. Script blocks are raw text there, so each is
// parsed again with the CFScript grammar. inFunction says n is inside a
// function, where a declared function is one that may never be called.
func tagSpans(n *sitter.Node, content []byte, inFunction bool, out *conditionalSpans) {
	switch n.Kind() {
	case "cf_function_tag":
		inFunction = true
	case "cf_if_tag", "ERROR":
		addSpan(out, n, 0)
	case "cf_tag":
		name := cfTagName(n, content)
		if conditionalTags[name] || (name == "cfmail" && hasRowsAttr(n, content)) {
			addSpan(out, n, 0)
		}
	case "cf_output_tag":
		// Over a query the body runs once a row, which may be never.
		if hasRowsAttr(n, content) {
			addSpan(out, n, 0)
		}
	case "cf_query_content", "cf_xml_content", "cf_savecontent_content":
		// The grammar keeps these bodies as text, so any branch inside makes
		// the whole of one uncertain.
		if hasBranchTag(n.Utf8Text(content)) {
			addSpan(out, n, 0)
		}
	case "cf_script_content", "cf_component_content":
		from, to := int(n.StartByte()), int(n.EndByte())
		script := content[from:to]

		tree := language.Parse(language.CFScript, script, nil)
		if tree == nil {
			addSpan(out, n, 0)

			return
		}
		defer tree.Close()

		scriptSpans(tree.RootNode(), script, from, inFunction, out)

		return
	}

	for i := range n.ChildCount() {
		tagSpans(n.Child(i), content, inFunction, out)
	}
}

// hasRowsAttr reports whether the tag at n has a query or group attribute.
func hasRowsAttr(n *sitter.Node, content []byte) bool {
	for i := range n.ChildCount() {
		child := n.Child(i)

		switch child.Kind() {
		case "cf_attribute_name":
			name := child.Utf8Text(content)
			if strings.EqualFold(name, "query") || strings.EqualFold(name, "group") {
				return true
			}
		case "cf_attribute", "cf_start_tag", "cf_tag_attributes":
			if hasRowsAttr(child, content) {
				return true
			}
		}
	}

	return false
}

// hasBranchTag reports whether unparsed text holds a tag whose body may not
// run.
func hasBranchTag(text string) bool {
	for _, tag := range []string{"<cfif", "<cfloop", "<cfwhile", "<cfswitch", "<cftry", "<cfthread"} {
		if parser.IndexFold(text, tag) >= 0 {
			return true
		}
	}

	// cfoutput and cfmail loop only when given rows to loop over.
	for _, tag := range []string{"<cfoutput", "<cfmail"} {
		for rest := text; ; {
			at := parser.IndexFold(rest, tag)
			if at < 0 {
				break
			}

			rest = rest[at+len(tag):]
			attrs, _, _ := strings.Cut(rest, ">")

			if parser.IndexFold(attrs, "query") >= 0 || parser.IndexFold(attrs, "group") >= 0 {
				return true
			}
		}
	}

	return false
}

func cfTagName(n *sitter.Node, content []byte) string {
	for i := range n.ChildCount() {
		start := n.Child(i)
		if start.Kind() != "cf_start_tag" {
			continue
		}

		for j := range start.ChildCount() {
			if name := start.Child(j); name.Kind() == "cf_tag_name" {
				text := strings.ToLower(strings.TrimPrefix(name.Utf8Text(content), "<"))
				if !strings.HasPrefix(text, "cf") {
					text = "cf" + text
				}

				return text
			}
		}
	}

	return ""
}

func scriptSpans(n *sitter.Node, src []byte, base int, inFunction bool, out *conditionalSpans) {
	switch n.Kind() {
	case "ERROR":
		addSpan(out, n, base)
	case "cfml_template_content":
		// A Lucee tag island is text to the grammar, like a query body.
		if hasBranchTag(n.Utf8Text(src)) {
			addSpan(out, n, base)
		}
	case "if_statement", "ternary_expression":
		addSpan(out, n.ChildByFieldName("consequence"), base)
		addSpan(out, n.ChildByFieldName("alternative"), base)
	case "for_statement", "for_in_statement", "while_statement", "do_statement":
		addSpan(out, n.ChildByFieldName("body"), base)
	case "function_expression", "arrow_function":
		addSpan(out, n.ChildByFieldName("body"), base)

		inFunction = true
	case "function_declaration":
		if inFunction {
			addSpan(out, n.ChildByFieldName("body"), base)
		}

		inFunction = true
	case "switch_statement", "catch_clause":
		addSpan(out, n.ChildByFieldName("body"), base)
	case "try_statement":
		addSpan(out, n.ChildByFieldName("body"), base)
	case "binary_expression":
		if op := n.ChildByFieldName("operator"); op != nil {
			switch strings.ToLower(op.Utf8Text(src)) {
			case "&&", "||", "and", "or", "?:", "??":
				addSpan(out, n.ChildByFieldName("right"), base)
			}
		}
	case "tag_statement":
		if tag := n.ChildByFieldName("tag"); tag != nil {
			name := strings.ToLower(tag.Utf8Text(src))
			if conditionalTags[name] || conditionalTags["cf"+name] || loopsOverRows(n, name, src) {
				addSpan(out, n, base)
			}
		}
	}

	for i := range n.ChildCount() {
		scriptSpans(n.Child(i), src, base, inFunction, out)
	}
}
