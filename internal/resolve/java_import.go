package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// javaImportSpan is one script `import` statement: the path it names, where
// it is, and the block it is in, which it is in scope to the end of.
type javaImportSpan struct {
	path       string
	at         int // offset of the statement
	blockStart int // offset of the block's `{`, or 0 at the top level
	blockEnd   int // offset of the block's `}`, or the text's length, plus one, for a block left open
}

// javaImports are the import statements in text, and whether text closes
// more blocks than it opens, which leaves the scope of each unknowable.
func javaImports(text string) (spans []javaImportSpan, unbalanced bool) {
	if lex.IndexFold(text, "import") < 0 {
		return nil, false
	}

	sc := parser.NewScriptScanner(text)

	var (
		open []int // offsets of the `{`s still open
		// pending are the spans of each open block, and of the top level
		// first, whose end is not known until the block closes.
		pending = [][]int{nil}
	)

	prev := ";"

	for {
		t := sc.NextSkipComments()
		if t.Kind == parser.TokEOF {
			break
		}

		switch t.Value {
		case "{":
			open = append(open, t.Offset)
			pending = append(pending, nil)
		case "}":
			if len(open) == 0 {
				return spans, true
			}

			for _, i := range pending[len(pending)-1] {
				spans[i].blockEnd = t.Offset
			}

			open = open[:len(open)-1]
			pending = pending[:len(pending)-1]
		}

		if (prev == "{" || prev == ";" || prev == "}") && strings.EqualFold(t.Value, "import") {
			path := javaImportPath(sc)
			if path == "" {
				return spans, true
			}

			start := 0
			if len(open) > 0 {
				start = open[len(open)-1]
			}

			pending[len(pending)-1] = append(pending[len(pending)-1], len(spans))
			spans = append(spans, javaImportSpan{path: path, at: t.Offset, blockStart: start, blockEnd: len(text) + 1})
			prev = ";"

			continue
		}

		prev = t.Value
	}

	return spans, false
}

// ImportedJavaClass is the Java class a bare name means at the end of prefix,
// the text before its use, and the evidence for it: the import naming it, a
// wildcard import of its package, or else the java.lang package Lucee imports
// implicitly. It is "" when the imports disagree, or prefix closes more blocks
// than it opens.
//
// Imports count only in the enclosing blocks: an `if` block's, or an inline
// component's, end with it, and sibling inline components can import
// different classes of one simple name.
func ImportedJavaClass(prefix, name string) (class, evidence string) {
	spans, unbalanced := javaImports(prefix)
	if unbalanced {
		return "", ""
	}

	return importedJavaClassAt(spans, len(prefix), name)
}

// importedJavaClassAt is ImportedJavaClass for a use at offset at, of the
// text spans were read from.
func importedJavaClassAt(spans []javaImportSpan, at int, name string) (class, evidence string) {
	explicit, wild := "", ""

	for _, s := range spans {
		if s.at >= at || at < s.blockStart || at >= s.blockEnd {
			continue
		}

		switch {
		case strings.HasSuffix(s.path, "."+name):
			if explicit != "" && explicit != s.path {
				return "", ""
			}

			explicit = s.path
		case strings.HasSuffix(s.path, ".*"):
			if wild != "" && wild != s.path {
				return "", ""
			}

			wild = s.path
		}
	}

	if explicit != "" {
		return explicit, "import " + explicit
	}

	if wild != "" {
		return strings.TrimSuffix(wild, "*") + name, "import " + wild
	}

	return "java.lang." + name, "Implicit java.lang class"
}

func javaImportPath(sc *parser.Scanner) string {
	t := sc.NextSkipComments()
	if t.Kind == parser.TokString && len(t.Value) >= 2 && sc.NextSkipComments().Value == ";" {
		return t.Value[1 : len(t.Value)-1]
	}

	var b strings.Builder
	for t.Kind == parser.TokIdent || t.Value == "*" {
		b.WriteString(t.Value)

		switch sc.NextSkipComments().Value {
		case ";":
			return b.String()
		case ".":
			b.WriteByte('.')
		default:
			return ""
		}

		t = sc.NextSkipComments()
	}

	return ""
}

// importedJavaStub is the Java class a bare component name that names no
// file means where the call is, when clif bundles a stub of that class: Lucee
// looks a name up as a component first and as a Java class second, through
// the file's imports and java.lang. `System::setProperty(…)`, and `new
// FileOutputStream(…)` under `import java.io.FileOutputStream;` in an inline
// component's body, name the JDK's classes, not missing components. A class
// with no stub (a jar's, which may not be installed) is "", and is the
// confidence layer's to weigh as evidence.
func (r *Resolver) importedJavaStub(comp string, call *parser.CallSite, pr *parser.ParseResult) string {
	if r.NativeEngine == "adobe" || comp == "" || strings.ContainsAny(comp, ".$#") || pr == nil || !call.HasSpan || int(call.StartByte) > len(pr.Content) {
		return ""
	}

	// Most files import nothing, and most names are no java.lang class.
	o := r.owner()
	spans := o.javaImportCache.get(&o.mu, pr, func() []javaImportSpan {
		spans, unbalanced := javaImports(pr.Content)
		if unbalanced {
			return []javaImportSpan{{}}
		}

		return spans
	})

	// A file closing more blocks than it opens: no import's scope is known.
	if len(spans) > 0 && spans[0].path == "" {
		return ""
	}

	class, evidence := importedJavaClassAt(spans, int(call.StartByte), comp)
	if frameworkapi.JavaStub(class) != "" {
		return class
	}

	// A wildcard's package need not hold the name: java.lang is imported
	// all the same.
	if strings.HasSuffix(evidence, ".*") && frameworkapi.JavaStub("java.lang."+comp) != "" {
		return "java.lang." + comp
	}

	return ""
}
