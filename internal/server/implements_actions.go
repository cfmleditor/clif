package server

import (
	"cmp"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

type missingIfaceMethod struct {
	fn        *parser.FunctionDef
	ifaceName string
	access    string // as the interface declares it, or public
}

// implementsPlan offers refactor code actions that insert stub
// implementations for interface methods declared in a CFC's `implements`
// attribute (including transitive parent interfaces) that are not yet declared
// on the component or inherited from its `extends` chain.
func (s *Server) implementsPlan(docURI uri.URI, content string, at protocol.Range) stubPlan {
	file := cfpath.FromURI(string(docURI))
	if !strings.EqualFold(filepath.Ext(file), ".cfc") {
		return stubPlan{}
	}

	ifaces := s.implementsForOpenDoc(docURI, content)
	if len(ifaces) == 0 {
		return stubPlan{}
	}

	// Asked on every cursor move. The declaration test is bounded; finding the
	// component's end is a scan of the whole body, so it is made only where the
	// closer can be: on the declaration, or on lines that hold a closing
	// token at all.
	onHeader := cursorInDeclaration(content, int(at.Start.Line))
	if !onHeader && !rangeMayHoldComponentClose(content, int(at.Start.Line), int(at.End.Line)) {
		return stubPlan{}
	}

	end, tags, ok := parser.ComponentBodyEnd(content)
	if !ok {
		return stubPlan{}
	}

	lines := parser.NewLineTable(content)
	endLine := lines.LineOf(end)

	onCloser := int(at.Start.Line) <= endLine && endLine <= int(at.End.Line)

	if !onHeader && !onCloser {
		return stubPlan{}
	}

	missing := s.missingInterfaceMethods(docURI, file, content, ifaces)
	if len(missing) == 0 {
		return stubPlan{}
	}

	plan := stubPlan{end: end, tags: tags}
	allStubs := make([]lifecycleStub, 0, len(missing))

	for _, m := range missing {
		allStubs = append(allStubs, interfaceMethodStub(m.fn, m.access))
	}

	if len(missing) > 1 {
		plan.add("Implement all missing interface methods", allStubs)
	}

	for i, m := range missing {
		plan.add("Implement "+m.fn.Name+"() from "+m.ifaceName, []lifecycleStub{allStubs[i]})
	}

	return plan
}

// maxClosePrefilterLines bounds the lines rangeMayHoldComponentClose reads; a
// selection wider than that is answered "maybe" without looking.
const maxClosePrefilterLines = 256

// rangeMayHoldComponentClose reports whether lines startLine to endLine (0-based,
// inclusive) could hold the end of a component's body. ComponentBodyEnd answers
// with the `}` that closes a script component or the start of the last
// `</cfcomponent>` or `</cfinterface>`, so a line that has neither a `}` nor
// `</cf` cannot be that line. A line is found by counting newlines, a scan
// orders of magnitude cheaper than tokenizing the component.
func rangeMayHoldComponentClose(content string, startLine, endLine int) bool {
	if startLine < 0 || endLine < startLine || endLine-startLine > maxClosePrefilterLines {
		return true
	}

	from := 0

	for range startLine {
		i := strings.IndexByte(content[from:], '\n')
		if i < 0 {
			return false
		}

		from += i + 1
	}

	to := from

	for range endLine - startLine + 1 {
		i := strings.IndexByte(content[to:], '\n')
		if i < 0 {
			to = len(content)

			break
		}

		to += i + 1
	}

	seg := content[from:to]

	return strings.IndexByte(seg, '}') >= 0 || parser.IndexFold(seg, "</cf") >= 0
}

func (s *Server) implementsForOpenDoc(docURI uri.URI, content string) []string {
	if pr := s.parseResultOf(docURI); pr != nil && pr.Content == content {
		return pr.Implements
	}

	if ifaces := s.index.ImplementsForFile(docURI); len(ifaces) > 0 {
		return ifaces
	}

	if parser.IndexFold(content, "implements") < 0 {
		return nil
	}

	return parser.Parse(docURI, content).Implements
}

func (s *Server) missingInterfaceMethods(docURI uri.URI, file, content string, ifaces []string) []missingIfaceMethod {
	res := s.getResolver()

	// Methods already present in the current buffer or inherited via `extends`.
	implemented := declaredFunctionNames(content)

	extSeen := map[string]bool{strings.ToLower(file): true}
	curExt, _ := s.index.ExtendsForFile(docURI)
	curDir := filepath.Dir(file)

	if curExt == "" {
		if pr := s.parseResultOf(docURI); pr != nil && pr.Content == content {
			curExt = pr.Extends
		}
	}

	for hops := 0; curExt != "" && hops < 64; hops++ {
		parentPath := res.ComponentPath(curExt, curDir)
		if parentPath == "" || extSeen[strings.ToLower(parentPath)] {
			break
		}

		extSeen[strings.ToLower(parentPath)] = true

		for _, fn := range res.EnsureIndexed(parentPath) {
			implemented[strings.ToLower(fn.Name)] = true
		}

		curExt, _ = s.index.ExtendsForFile(cfpath.ToURI(parentPath))
		curDir = filepath.Dir(parentPath)
	}

	// BFS over declared interfaces and their parent interfaces (`extends`).
	var (
		ifaceSeen = map[string]bool{strings.ToLower(file): true}
		queue     []string
	)

	enqueueIface := func(name, dir string) {
		p := res.ComponentPath(name, dir)
		if p == "" || ifaceSeen[strings.ToLower(p)] {
			return
		}

		ifaceSeen[strings.ToLower(p)] = true
		queue = append(queue, p)
	}

	for _, name := range ifaces {
		enqueueIface(name, filepath.Dir(file))
	}

	var (
		missing    []missingIfaceMethod
		methodSeen = map[string]bool{}
	)

	for hops := 0; len(queue) > 0 && hops < 64; hops++ {
		ifacePath := queue[0]
		queue = queue[1:]

		ifaceBase := strings.TrimSuffix(filepath.Base(ifacePath), filepath.Ext(ifacePath))

		var access map[string]string // read for the first method missing

		for _, fn := range res.EnsureIndexed(ifacePath) {
			if fn.Generated || fn.Name == "" {
				continue
			}

			key := strings.ToLower(fn.Name)
			if implemented[key] || methodSeen[key] {
				continue
			}

			methodSeen[key] = true

			if access == nil {
				access = s.interfaceAccess(ifacePath)
			}

			missing = append(missing, missingIfaceMethod{fn: fn, ifaceName: ifaceBase, access: cmp.Or(access[key], "public")})
		}

		if parentExt, _ := s.index.ExtendsForFile(cfpath.ToURI(ifacePath)); parentExt != "" {
			enqueueIface(parentExt, filepath.Dir(ifacePath))
		}

		for _, parent := range s.index.ImplementsForFile(cfpath.ToURI(ifacePath)) {
			enqueueIface(parent, filepath.Dir(ifacePath))
		}
	}

	return missing
}

// interfaceAccess is the access of the methods the interface in file declares
// remote or package, by lowercased name. A method implementing one is given
// it: a remote method written public can no longer be requested.
func (s *Server) interfaceAccess(file string) map[string]string {
	out := map[string]string{}

	content, ok := s.getDocument(cfpath.ToURI(file))
	if !ok {
		var err error
		if content, err = s.readDiskFile(file); err != nil {
			return out
		}
	}

	spans := parser.FunctionSpansOf(file, content)
	for i := range spans {
		if access := strings.ToLower(spans[i].Access); access == "remote" || access == "package" {
			out[strings.ToLower(spans[i].Name)] = access
		}
	}

	return out
}

func interfaceMethodStub(fn *parser.FunctionDef, access string) lifecycleStub {
	return lifecycleStub{
		name:   fn.Name,
		script: formatScriptMethodStub(fn, access),
		tags:   formatTagMethodStub(fn, access),
	}
}

func formatScriptMethodStub(fn *parser.FunctionDef, access string) string {
	var b strings.Builder

	b.WriteString(access)
	b.WriteByte(' ')

	if fn.ReturnType != "" {
		b.WriteString(fn.ReturnType)
		b.WriteByte(' ')
	}

	b.WriteString("function ")
	b.WriteString(fn.Name)
	b.WriteByte('(')

	if len(fn.Arguments) > 0 {
		b.WriteByte(' ')

		for i := range fn.Arguments {
			arg := &fn.Arguments[i]
			if i > 0 {
				b.WriteString(", ")
			}

			if arg.Required {
				b.WriteString("required ")
			}

			if arg.Type != "" {
				b.WriteString(arg.Type)
				b.WriteByte(' ')
			}

			b.WriteString(arg.Name)

			if def := arg.DefaultExpr(); def != "" {
				b.WriteString(" = ")
				b.WriteString(def)
			}
		}

		b.WriteByte(' ')
	}

	b.WriteString(") {\n\t// TODO: implement")

	// A method that returns a value cannot be left empty: CFML refuses a
	// function whose return type is not void or any and which returns nothing.
	// A made-up value (an empty string, 0) would let a caller carry on as if
	// the method worked, so the stub says plainly that it does not yet.
	if returnsValue(fn.ReturnType) {
		b.WriteString("\n\tthrow( type = \"NotImplemented\", message = \"" + fn.Name + "() is not implemented\" );")
	}

	b.WriteString("\n}")

	return b.String()
}

// returnsValue reports whether a function declared to return returnType must
// return one: any type but void, any and none.
func returnsValue(returnType string) bool {
	switch strings.ToLower(strings.TrimSpace(returnType)) {
	case "", "void", "any":
		return false
	default:
		return true
	}
}

func formatTagMethodStub(fn *parser.FunctionDef, access string) string {
	var b strings.Builder

	b.WriteString(`<cffunction name="`)
	b.WriteString(fn.Name)
	b.WriteString(`" access="`)
	b.WriteString(access)
	b.WriteByte('"')

	if fn.ReturnType != "" {
		b.WriteString(` returntype="`)
		b.WriteString(fn.ReturnType)
		b.WriteByte('"')
	}

	b.WriteString(">\n")

	for _ai := range fn.Arguments {
		arg := &fn.Arguments[_ai]

		b.WriteString("\t<cfargument name=\"")
		b.WriteString(arg.Name)
		b.WriteByte('"')

		if arg.Type != "" {
			b.WriteString(` type="`)
			b.WriteString(arg.Type)
			b.WriteByte('"')
		}

		if arg.Required {
			b.WriteString(` required="true"`)
		}

		if def := arg.DefaultExpr(); def != "" {
			b.WriteString(` default="` + defaultToTagAttribute(def) + `"`)
		}

		b.WriteString(">\n")
	}

	if returnsValue(fn.ReturnType) {
		b.WriteString("\t<cfthrow type=\"NotImplemented\" message=\"" + fn.Name + "() is not implemented\">\n")
	}

	b.WriteString("</cffunction>")

	return b.String()
}

// defaultToTagAttribute is a default written as a CFML expression, as the text
// of a <cfargument>'s default="..." attribute: a string literal is its
// contents, a number or true or false is itself, and any other expression is
// evaluated, in hashes. Quotes inside hashes are the expression's own and stay
// as they are written; only those of the text around them are doubled.
func defaultToTagAttribute(expr string) string {
	switch {
	case len(expr) >= 2 && (expr[0] == '"' || expr[0] == '\'') && expr[len(expr)-1] == expr[0] && isOneQuotedString(expr):
		text := expr[1 : len(expr)-1]
		if expr[0] == '"' {
			return text
		}

		if !strings.Contains(text, "#") {
			return strings.ReplaceAll(strings.ReplaceAll(text, "''", "'"), `"`, `""`)
		}
	case isPlainLiteral(expr):
		return expr
	}

	return "#" + expr + "#"
}

// isOneQuotedString reports whether expr, which starts and ends with the same
// quote, is a single string literal: the quote does not close and open again
// inside it (`"a" & "b"` is an expression, `"a""b"` a string).
func isOneQuotedString(expr string) bool {
	quote := expr[0]

	for i := 1; i < len(expr)-1; i++ {
		if expr[i] != quote {
			continue
		}

		if expr[i+1] == quote && i+1 < len(expr)-1 {
			i++

			continue
		}

		return false
	}

	return true
}

// isPlainLiteral reports whether expr is a number or true or false.
func isPlainLiteral(expr string) bool {
	if lower := strings.ToLower(expr); lower == "true" || lower == "false" {
		return true
	}

	_, err := strconv.ParseFloat(expr, 64)

	return err == nil
}
