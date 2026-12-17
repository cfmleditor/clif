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

// certainSpans are the assignment targets that are sure to be written when
// their function reaches them: at its top level, or inside blocks that always
// run. Everything else (a branch, loop, try, closure, comment, raw text, or
// anything the grammar could not parse) is left out, so a construct nobody
// thought of keeps taint rather than clearing it.
type certainSpans []byteSpan

func (s certainSpans) contains(at int) bool {
	for _, span := range s {
		if at >= span.from && at < span.to {
			return true
		}
	}

	return false
}

func findCertainSpans(fc *FileContext) certainSpans {
	var out certainSpans

	if isWholeScript(fc) {
		tree := language.Parse(language.CFScript, fc.Content, nil)
		if tree == nil {
			return nil
		}
		defer tree.Close()

		walkCertain(tree.RootNode(), fc.Content, 0, false, &out)

		return out
	}

	if tree := fc.Tree(); tree != nil {
		walkCertain(tree.RootNode(), fc.Content, 0, false, &out)
	}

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

// loopsOverRows reports whether the script tag statement at n has a query or
// group attribute.
func loopsOverRows(n *sitter.Node, src []byte) bool {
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

// alwaysRuns are the tags whose bodies run exactly once when reached.
var alwaysRuns = map[string]bool{
	"cfcomponent": true, "cffunction": true, "cflock": true, "cftransaction": true,
	"cfsilent": true, "cfprocessingdirective": true, "cfsavecontent": true,
}

// walkCertain walks a CFML or CFScript tree, following only what is certain to
// run. src is what n was parsed from and base its offset in the file.
// inFunction says n is inside a function the tree recognised.
func walkCertain(n *sitter.Node, src []byte, base int, inFunction bool, out *certainSpans) {
	switch n.Kind() {
	case "assignment_expression", "variable_declarator":
		// Only the target: the value may hold a closure.
		target := n.ChildByFieldName("left")
		if target == nil {
			target = n.ChildByFieldName("name")
		}

		if inFunction && target != nil {
			*out = append(*out, byteSpan{base + int(target.StartByte()), base + int(target.EndByte())})
		}

		return
	case "cf_function_tag", "function_declaration":
		// A function declared in another may never be called, and one that
		// did not parse cleanly may hide a branch.
		if inFunction || n.HasError() {
			return
		}

		inFunction = true
	case "tag_statement":
		tag := n.ChildByFieldName("tag")
		if tag == nil || !runsOnce(strings.ToLower(tag.Utf8Text(src)), loopsOverRows(n, src)) {
			return
		}
	case "cf_tag":
		if !runsOnce(cfTagName(n, src), hasRowsAttr(n, src)) {
			return
		}
	case "cf_output_tag":
		if hasRowsAttr(n, src) {
			return
		}
	case "try_statement":
		// Only the finally block is sure to run.
		if finalizer := n.ChildByFieldName("finalizer"); finalizer != nil {
			walkCertain(finalizer, src, base, inFunction, out)
		}

		return
	case "cf_script_content", "cf_component_content":
		// The CFML grammar keeps script as text, so it is parsed again.
		from, to := int(n.StartByte()), int(n.EndByte())
		script := src[from:to]

		tree := language.Parse(language.CFScript, script, nil)
		if tree == nil {
			return
		}
		defer tree.Close()

		walkCertain(tree.RootNode(), script, base+from, inFunction, out)

		return
	case "program", "component", "component_body", "statement_block", "expression_statement",
		"variable_declaration", "element", "cf_component_tag", "cf_script_tag", "cf_set_tag",
		"cf_savecontent_tag", "cf_savecontent_body", "finally_clause":
	default:
		return
	}

	for i := range n.ChildCount() {
		walkCertain(n.Child(i), src, base, inFunction, out)
	}
}

// runsOnce reports whether the body of the tag named (with or without "cf")
// runs exactly once. An output or mail block does unless it has rows to loop
// over.
func runsOnce(name string, overRows bool) bool {
	if !strings.HasPrefix(name, "cf") {
		name = "cf" + name
	}

	if name == "cfoutput" || name == "cfmail" {
		return !overRows
	}

	return alwaysRuns[name]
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
