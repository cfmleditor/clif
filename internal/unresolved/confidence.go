package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// Inference is evidence for a possible binding, never an input to resolution.
type Inference struct {
	Policy    string   `json:"policy"`
	Target    string   `json:"target"`
	Ownership string   `json:"ownership"`
	Evidence  []string `json:"evidence"`
}

func inferred(policy, target string, evidence ...string) *Inference {
	return &Inference{Policy: policy, Target: target, Ownership: "unproven", Evidence: evidence}
}

func (a *annotator) infer(c *Call, site *parser.CallSite, fsys vfs.FS, engine string) *Inference {
	if c.Unchecked != 0 || c.This || !site.HasSpan {
		return nil
	}

	if c.Category == CategoryMethod && engine != "lucee" {
		return a.dbInfoFallback(c, site)
	}

	if c.Category != CategoryVariable || c.Variable == "" {
		return nil
	}
	// A diagnostic has no byte offset. A chained call on the same line
	// must not borrow evidence belonging to a direct call.
	for i := range a.calls {
		s := &a.calls[i]
		if s.Line == c.Line && s.Caller == c.Caller && s.Variable == c.Variable && s.FuncName == c.Function && s.StartByte != site.StartByte {
			return nil
		}
	}

	if a.receiverRebound(site) {
		return nil
	}

	if guess := a.javaPath(site); guess != nil {
		return guess
	}

	if len(site.Chain) != 0 {
		return nil
	}

	methods := a.receiverMethods(site)
	if c.CandidateCount == 0 && len(methods) > 1 {
		if family := nativetype.Guess(methods); family != "" {
			return inferred("native-methods", family, describeMethods(methods))
		}
	}

	if c.CandidateCount != 1 || len(c.Candidates) != 1 || c.Candidates[0].Confidence != ConfidenceHigh {
		return nil
	}

	target := c.Candidates[0].File
	policy := "receiver-methods"

	if len(methods) == 1 {
		scope, _, scoped := strings.Cut(strings.ToLower(c.Variable), ".")
		if !scoped || !nameAffinity(receiverName(site), target) {
			return nil
		}

		switch scope {
		case "application", "request", "variables", "this", "rc", "prc":
			policy = "scoped-name"
		default:
			return nil
		}
	}

	if !a.visibleMethods(fsys, target, methods) {
		return nil
	}

	return inferred(policy, target, c.Candidates[0].Basis...)
}

// A declaration in the workspace may be private or package-local.
// Read access from the declaring file even for inherited methods.
func (a *annotator) visibleMethods(fsys vfs.FS, path string, methods []string) bool {
	for _, method := range methods {
		def := a.resolver.LookupFuncWithExtends(path, method)
		if def == nil || !def.URI.IsFile() {
			return false
		}

		if def.Generated {
			continue
		}

		owner := fileuri.Path(def.URI)

		if a.access == nil {
			a.access = make(map[string]map[string]bool)
		}

		if _, ok := a.access[owner]; !ok {
			data, err := fsys.ReadFile(owner)
			if err != nil {
				return false
			}

			visible := map[string]bool{}

			spans := parser.FunctionSpansOf(owner, string(data))
			for i := range spans {
				s := &spans[i]
				key := strings.ToLower(s.Name)
				_, duplicate := visible[key]
				visible[key] = !duplicate && (s.Access == "" || strings.EqualFold(s.Access, "public") || strings.EqualFold(s.Access, "remote"))
			}

			a.access[owner] = visible
		}

		if !a.access[owner][strings.ToLower(method)] {
			return false
		}
	}

	return true
}

// Token comparison keeps comments, text in strings and adjacent functions
// from supplying evidence for a runtime-specific fallback.
func evidenceTokens(source string) string {
	scanner := parser.NewScriptScanner(source)

	var b strings.Builder

	for {
		t := scanner.NextSkipComments()
		if t.Kind == parser.TokEOF {
			return b.String()
		}

		v := t.Value
		if t.Kind == parser.TokString && len(v) >= 2 {
			v = "\"" + v[1:len(v)-1] + "\""
		}

		b.WriteString(strings.ToLower(v))
		b.WriteByte(0)
	}
}

func (a *annotator) dbInfoFallback(c *Call, site *parser.CallSite) *Inference {
	method := strings.ToLower(c.Function)
	if (method != "columns" && method != "version") || !strings.EqualFold(c.Reason, "method '"+method+"' not found in dbinfo") {
		return nil
	}

	const guard = `if(structKeyExists(server,"lucee")||structKeyExists(server,"railo")){`

	body := guard + `return new DBInfo().getTableColumns(datasource=getDatasource(),table=arguments.table);}
 return new dbinfo(datasource=getDatasource(),table=arguments.table).columns();`
	if method == "version" {
		body = guard + `return new DBInfo().getDatabaseType(datasource=getDatasource()).database_productName;}
 return new dbinfo(datasource=getDatasource()).version().database_productName;`
	}

	spans := a.pr.FunctionSpans()
	for i := range spans {
		s := &spans[i]
		if s.Name == site.Caller && s.Body <= int(site.StartByte) && int(site.StartByte) < s.BodyEnd && evidenceTokens(s.BodyText(a.pr.Content)) == evidenceTokens(body) {
			return inferred("engine-fallback", "Adobe ColdFusion DBInfo."+method, "Lucee and Railo branches return before the engine call", "A sibling DBInfo.cfc may shadow the runtime component")
		}
	}

	return nil
}

// Path.register and Path.toFile together describe the watch-service API.
// A method name alone is insufficient, particularly for register().
func (a *annotator) javaPath(site *parser.CallSite) *Inference {
	if !strings.HasPrefix(strings.ToLower(site.Variable), "arguments.") || site.Caller == "" {
		return nil
	}

	var register, toFile bool

	for i := range a.calls {
		s := &a.calls[i]
		if s.Caller != site.Caller || !strings.EqualFold(s.Variable, site.Variable) {
			continue
		}

		switch {
		case len(s.Chain) == 0 && strings.EqualFold(s.FuncName, "register"):
			register = true
		case len(s.Chain) == 0 && strings.EqualFold(s.FuncName, "toFile"):
			toFile = true
		case len(s.Chain) == 1 && strings.EqualFold(parser.CallHopName(s.Chain[0]), "toFile") && strings.EqualFold(s.FuncName, "listFiles"):
			toFile = true
		default:
			return nil
		}
	}

	if !register || !toFile {
		return nil
	}

	if !a.pathArgument(site) {
		return nil
	}

	return inferred("java-return", "java.nio.file.Path", "java.io.File.toPath() passed to "+site.Caller, "Path.register() and Path.toFile()")
}

// Do not pool evidence across replacements of a receiver or its owner.
func (a *annotator) receiverRebound(site *parser.CallSite) bool {
	scope := a.pr.FuncScopeAt(int(site.Line))
	receiver := strings.TrimPrefix(strings.ToLower(site.Variable), "local.")
	writes := a.pr.Assignments()
	count := 0

	for i := range writes {
		w := &writes[i]
		if scope.Start >= 0 && (w.Line < scope.Start || w.Line > scope.End) {
			continue
		}

		target := strings.TrimPrefix(strings.ToLower(w.Target), "local.")
		if target == receiver || strings.HasPrefix(receiver, target+".") {
			count++
			if count > 1 || strings.HasPrefix(receiver, "arguments.") {
				return true
			}
		}
	}

	return false
}

// Require a Java File constructor and a direct first argument in the same
// function. An unrelated class name elsewhere in the file is not evidence.
func (a *annotator) pathArgument(site *parser.CallSite) bool {
	first := false

	for i := range a.pr.Funcs {
		f := &a.pr.Funcs[i]
		if strings.EqualFold(f.Name, site.Caller) && len(f.Arguments) > 0 && strings.EqualFold(site.Variable, "arguments."+f.Arguments[0].Name) {
			first = true

			break
		}
	}

	if !first {
		return false
	}

	spans := a.pr.FunctionSpans()
	for i := range spans {
		body := spans[i].BodyText(a.pr.Content)
		if !strings.Contains(strings.ToLower(body), "java.io.file") {
			continue
		}

		before, after, found := strings.Cut(evidenceTokens(body), evidenceTokens(`=createObject("java","java.io.File").init(`))
		if !found {
			continue
		}

		// Match complete tokens so a call to relisten() cannot establish listen().
		prefix := strings.Split(strings.TrimSuffix(before, "\x00"), "\x00")
		if len(prefix) < 2 || prefix[len(prefix)-2] != "var" {
			continue
		}

		name := prefix[len(prefix)-1]
		if strings.Contains(after, "\x00"+evidenceTokens(name+"=")) {
			continue
		}

		call := "\x00" + evidenceTokens(site.Caller+"("+name+".toPath()")
		if strings.Contains(after, call+",\x00") || strings.Contains(after, call+")\x00") {
			return true
		}
	}

	return false
}
