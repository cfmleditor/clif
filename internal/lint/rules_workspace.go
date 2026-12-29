package lint

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

func init() {
	registerWorkspaceRules(DefaultRegistry)
}

func registerWorkspaceRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "UNUSED_PRIVATE_METHOD",
		DefaultSeverity: "INFO",
		Check:           checkUnusedPrivateMethod,
	})
	reg.Register(Rule{
		Code:            "INVALID_EXTENDS_TARGET",
		DefaultSeverity: "ERROR",
		Check:           checkInvalidExtendsTarget,
	})
	reg.Register(Rule{
		Code:            "INVALID_IMPLEMENTS_TARGET",
		DefaultSeverity: "ERROR",
		Check:           checkInvalidImplementsTarget,
	})
	reg.Register(Rule{
		Code:            "MISSING_INTERFACE_METHOD",
		DefaultSeverity: "ERROR",
		Check:           checkMissingInterfaceMethod,
	})
}

// specialPrivateMethods are the methods the engine itself calls: a constructor
// and the events. The docs list the events as functions, but none is one a
// method of that name could hide.
var specialPrivateMethods = map[string]bool{
	"init":               true,
	"onmissingmethod":    true,
	"onapplicationstart": true,
	"onapplicationend":   true,
	"onsessionstart":     true,
	"onsessionend":       true,
	"onrequeststart":     true,
	"onrequest":          true,
	"onrequestend":       true,
	"oncfcRequest":       true,
	"oncfcrequest":       true,
	"onerror":            true,
	"onmissingtemplate":  true,
	"onserverstart":      true,
	"onabort":            true,
}

// checkUnusedPrivateMethod flags `private` methods in a .cfc that are never
// referenced anywhere in the same component (neither called nor passed by name).
func checkUnusedPrivateMethod(fc *FileContext) []report.Issue {
	if !strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return nil
	}

	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()

	var privates []privMethodHeader

	privateSet := map[string]bool{}

	for i := range spans {
		sp := &spans[i]
		if sp.Name == "" || sp.Start < 0 {
			continue
		}

		low := strings.ToLower(sp.Name)
		if specialPrivateMethods[low] {
			continue
		}

		if !isPrivateFunctionSpan(src, sp) {
			continue
		}

		declEnd := sp.Body
		if declEnd <= sp.Start {
			declEnd = sp.Start + len(sp.Name)
		}

		privates = append(privates, privMethodHeader{
			name:      sp.Name,
			low:       low,
			start:     sp.Start,
			declStart: sp.Start,
			declEnd:   declEnd,
		})
		privateSet[low] = true
	}

	if len(privates) == 0 {
		return nil
	}

	// Collect every identifier occurrence across the file outside private method headers.
	referenced := collectPrivateMethodRefs(fc, privateSet, privates)
	privateRefsInIncludes(fc, privateSet, referenced)

	if !allNamed(privateSet, referenced) {
		privateRefsInSubclasses(fc, privateSet, referenced)
	}

	pr := fc.ParseResult()
	baseDir := filepath.Dir(fc.Path)

	var out []report.Issue

	for _, pm := range privates {
		if referenced[pm.low] {
			continue
		}

		// An override of a method an ancestor declares is a hook the
		// ancestor calls, which dispatches to this component's version.
		if fc.Resolver != nil && pr.Extends != "" && !isBuiltinBaseComponent(pr.Extends) &&
			fc.Resolver.ResolveFunc(pr.Extends, pm.name, baseDir) != nil {
			continue
		}

		out = append(out, issueInFunc(fc, pm.start, fmt.Sprintf("Private method %s is never used in this component.", pm.name), pm.name, pm.name))
	}

	return out
}

// privateRefsInIncludes adds to used the targets named in the templates the
// component includes directly: a mixin template's code runs as the
// component's, so a call there to a private method is a use of it.
func privateRefsInIncludes(fc *FileContext, targets, used map[string]bool) {
	if fc.Resolver == nil || fc.Resolver.FS == nil {
		return
	}

	for _, raw := range parser.ExtractIncludes(fc.Text()) {
		inc := fc.Resolver.IncludePath(raw, fc.Path)
		if inc == "" {
			continue
		}

		content, err := fc.Resolver.FS.ReadFile(inc)
		if err != nil {
			continue
		}

		ifc := &FileContext{Path: inc, Content: normalizeLineBreaks(content)}
		maps.Copy(used, collectPrivateMethodRefs(ifc, targets, []privMethodHeader(nil)))
		ifc.Close()
	}
}

// privMethodHeader is a private method of the component being linted: its
// name and where its declaration's header lies, which is not a use of it.
type privMethodHeader struct {
	name      string
	low       string
	start     int
	declStart int
	declEnd   int
}

func isPrivateFunctionSpan(src string, sp *parser.FunctionSpan) bool {
	if strings.EqualFold(sp.Access, "private") {
		return true
	}

	if sp.Start < 0 || sp.Body <= sp.Start {
		return false
	}

	header := src[sp.Start:sp.Body]
	if sp.Params < 0 {
		for _, tag := range parser.CFTags(header, "cffunction") {
			if !tag.Close {
				acc, ok := tag.Attr("access")

				return ok && strings.EqualFold(strings.TrimSpace(acc), "private")
			}
		}

		return false
	}

	sc := parser.NewSourceScanner(header)
	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return false
		}

		if tok.Kind == parser.TokIdent {
			low := strings.ToLower(tok.Value)
			if low == "function" {
				return false
			}

			if low == "private" {
				return true
			}
		}
	}
}

type declHeaderRange struct {
	low   string
	start int
	end   int
}

func collectPrivateMethodRefs[T interface {
	~struct {
		name      string
		low       string
		start     int
		declStart int
		declEnd   int
	}
}](fc *FileContext, targets map[string]bool, privates []T) map[string]bool {
	headers := make([]declHeaderRange, len(privates))
	for i := range privates {
		p := struct {
			name      string
			low       string
			start     int
			declStart int
			declEnd   int
		}(privates[i])
		headers[i] = declHeaderRange{low: p.low, start: p.declStart, end: p.declEnd}
	}

	inOwnHeader := func(low string, absOff int) bool {
		for _, h := range headers {
			if h.low == low && absOff >= h.start && absOff < h.end {
				return true
			}
		}

		return false
	}

	used := map[string]bool{}

	var scanScript func(text string, baseOffset int)

	scanScript = func(text string, baseOffset int) {
		sc := parser.NewSourceScanner(text)

		for {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF {
				break
			}

			if tok.Kind == parser.TokString {
				strText := unquoteCFMLString(tok.Value)
				if parser.IsLoopCondition(text, tok.Offset) {
					scanScript(strText, baseOffset+tok.Offset+1)
				} else {
					scanHashForTargets(strText, targets, used)
					namedInList(strText, targets, used)
				}

				continue
			}

			if tok.Kind != parser.TokIdent {
				continue
			}

			low := strings.ToLower(tok.Value)
			if !targets[low] {
				continue
			}

			if !inOwnHeader(low, baseOffset+tok.Offset) {
				used[low] = true
			}
		}
	}

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			scanScript(r.Text, r.Offset)
		} else {
			forEachMarkupPart(r.Text, func(part string, _ int) {
				scanHashForTargets(part, targets, used)
			})
		}
	}

	forEachLoopCondition(fc.Tags("cfloop", "cfwhile"), scanScript)

	for _, tag := range fc.Tags("cfset", "cfif", "cfelseif", "cfreturn", "cfinvoke") {
		if tag.Close {
			continue
		}

		if strings.EqualFold(tag.Name, "cfinvoke") {
			if m, ok := tag.Attr("method"); ok {
				low := strings.ToLower(strings.TrimSpace(m))
				if targets[low] {
					used[low] = true
				}
			}

			continue
		}

		body := tag.Text()
		if len(body) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		scanScript(body[innerStart:len(body)-1], tag.Start+innerStart)
	}

	return used
}

// namedInList marks as used each target that text, a string in code, names: on
// its own or in a list. Frameworks are told by name which method to call, as
// `filters(through="requireAuth")` and `invoke(this, "save")` do.
func namedInList(text string, targets, used map[string]bool) {
	for name := range strings.SplitSeq(text, ",") {
		if low := strings.ToLower(strings.TrimSpace(name)); targets[low] {
			used[low] = true
		}
	}
}

func scanHashForTargets(text string, targets, used map[string]bool) {
	forEachHashExpr(text, func(expr string, _ int) {
		sc := parser.NewSourceScanner(expr)
		for {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF {
				return
			}

			if tok.Kind == parser.TokIdent {
				low := strings.ToLower(tok.Value)
				if targets[low] {
					used[low] = true
				}
			}
		}
	})
}

func isBuiltinBaseComponent(target string) bool {
	low := strings.ToLower(strings.TrimSpace(target))

	return low == "" ||
		strings.Contains(low, "#") ||
		strings.HasPrefix(low, "web-inf.") ||
		strings.HasPrefix(low, "lucee.") ||
		strings.HasPrefix(low, "coldfusion.") ||
		strings.HasPrefix(low, "cfide.")
}

// componentHeaderAttrOffset is where the component's declaration writes attr. A
// comment above it may use the same word (`This component extends ...`).
func componentHeaderAttrOffset(src, attr string) int {
	if header, ok := parser.ComponentOutline(src); ok {
		sc := parser.NewScriptScanner(src[header.Start:])

		for {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF || tok.Kind == parser.TokLBrace || tok.Kind == parser.TokGT {
				break
			}

			if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, attr) && sc.PeekSkipComments().Kind == parser.TokEquals {
				return header.Start + tok.Offset
			}
		}
	}

	if off := parser.IndexFold(src, attr); off >= 0 {
		return off
	}

	return 0
}

// checkInvalidExtendsTarget flags `extends="..."` targets that cannot be
// resolved in the workspace index/mappings.
func checkInvalidExtendsTarget(fc *FileContext) []report.Issue {
	if fc.Resolver == nil || !strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return nil
	}

	pr := fc.ParseResult()
	ext := strings.TrimSpace(pr.Extends)

	if isBuiltinBaseComponent(ext) {
		return nil
	}

	if fc.Resolver.ComponentPath(ext, filepath.Dir(fc.Path)) != "" {
		return nil
	}

	off := componentHeaderAttrOffset(fc.Text(), "extends")

	return []report.Issue{fc.IssueAt(off, fmt.Sprintf("Extended component %q could not be resolved.", ext), ext)}
}

// checkInvalidImplementsTarget flags `implements="..."` interface targets that
// cannot be resolved in the workspace index/mappings.
func checkInvalidImplementsTarget(fc *FileContext) []report.Issue {
	if fc.Resolver == nil || !strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return nil
	}

	pr := fc.ParseResult()
	if len(pr.Implements) == 0 {
		return nil
	}

	baseDir := filepath.Dir(fc.Path)

	// An interface's parents after its first are listed with these.
	attr, message := "implements", "Implemented interface %q could not be resolved."
	if isInterfaceFile(fc.Text()) {
		attr, message = "extends", "Extended component %q could not be resolved."
	}

	off := componentHeaderAttrOffset(fc.Text(), attr)

	var out []report.Issue

	for _, raw := range pr.Implements {
		iface := strings.TrimSpace(raw)
		if isBuiltinBaseComponent(iface) {
			continue
		}

		if fc.Resolver.ComponentPath(iface, baseDir) == "" {
			out = append(out, fc.IssueAt(off, fmt.Sprintf(message, iface), iface))
		}
	}

	return out
}

// checkMissingInterfaceMethod flags methods declared on an implemented
// interface (or its parent interfaces) that are not implemented by the
// component or its extends chain.
func checkMissingInterfaceMethod(fc *FileContext) []report.Issue {
	if fc.Resolver == nil || !strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return nil
	}

	pr := fc.ParseResult()
	if len(pr.Implements) == 0 || isInterfaceFile(fc.Text()) {
		return nil
	}

	// Build local implemented method set (including synthesized accessors in pr.Funcs).
	implemented := map[string]bool{}

	for i := range pr.Funcs {
		low := strings.ToLower(pr.Funcs[i].Name)
		implemented[low] = true

		if low == "onmissingmethod" {
			return nil
		}
	}

	baseDir := filepath.Dir(fc.Path)
	off := componentHeaderAttrOffset(fc.Text(), "implements")

	var missing []string

	seenMissing := map[string]bool{}

	for _, raw := range pr.Implements {
		iface := strings.TrimSpace(raw)
		if isBuiltinBaseComponent(iface) {
			continue
		}

		ifacePath := fc.Resolver.ComponentPath(iface, baseDir)
		if ifacePath == "" {
			continue
		}

		for _, req := range collectInterfaceMethods(fc, ifacePath) {
			low := strings.ToLower(req)
			if implemented[low] || seenMissing[low] {
				continue
			}

			if pr.Extends != "" && fc.Resolver.ResolveFunc(pr.Extends, req, baseDir) != nil {
				continue
			}

			seenMissing[low] = true

			missing = append(missing, req)
		}
	}

	slices.Sort(missing)

	out := make([]report.Issue, 0, len(missing))
	for _, m := range missing {
		out = append(out, fc.IssueAt(off, fmt.Sprintf("Component is missing required interface method %s().", m), m))
	}

	return out
}

func isInterfaceFile(src string) bool {
	header, ok := parser.ComponentOutline(src)

	return ok && header.IsInterface
}

func collectInterfaceMethods(fc *FileContext, ifacePath string) []string {
	visited := map[string]bool{}

	var methods []string

	var walk func(path string)

	walk = func(path string) {
		clean := filepath.Clean(path)
		if visited[clean] {
			return
		}

		visited[clean] = true

		for _, fn := range fc.Resolver.EnsureIndexed(clean) {
			if fn.Name != "" {
				methods = append(methods, fn.Name)
			}
		}

		parents := fc.Resolver.Index.ImplementsForFile(cfpath.ToURI(clean))
		if ext, _ := fc.Resolver.Index.ExtendsForFile(cfpath.ToURI(clean)); ext != "" {
			parents = append(parents, ext)
		}

		for _, name := range parents {
			if parent := fc.Resolver.ComponentPath(name, filepath.Dir(clean)); parent != "" {
				walk(parent)
			}
		}
	}

	walk(ifacePath)

	return methods
}
