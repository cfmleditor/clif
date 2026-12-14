package unresolved

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// Inference is evidence for a possible binding, never an input to resolution.
type Inference struct {
	Level     string   `json:"level"`
	Policy    string   `json:"policy"`
	Target    string   `json:"target"`
	Ownership string   `json:"ownership"`
	Evidence  []string `json:"evidence"`
}

func inferred(level, policy, target string, evidence ...string) *Inference {
	return &Inference{Level: level, Policy: policy, Target: target, Ownership: "unproven", Evidence: evidence}
}

func (a *annotator) infer(c *Call, site *parser.CallSite, fsys vfs.FS, engine string) *Inference {
	if c.Unchecked != 0 || c.This || !site.HasSpan {
		return nil
	}

	repeatedGetter := false

	// A diagnostic has no byte offset. A chained call on the same line
	// must not borrow evidence belonging to a direct call.
	for _, idx := range a.callsOnLine(c.Line) {
		s := &a.calls[idx]
		if s.Caller == c.Caller && s.Variable == c.Variable && s.FuncName == c.Function && s.StartByte != site.StartByte {
			// Repeated bare calls use the same workspace evidence regardless of offset.
			if c.Category == CategoryMethod && c.Variable == "" && s.HasSpan && !s.This && len(s.Chain) == 0 && len(site.Chain) == 0 && openWorldPolicy(c) == "runtime-function-mixin" {
				continue
			}

			if c.Category == CategoryVariable && s.HasSpan && !s.This && len(s.Chain) == 1 && len(site.Chain) == 1 && s.Chain[0] == site.Chain[0] {
				repeatedGetter = true

				continue
			}

			return nil
		}
	}

	// Only the getter return is independent of which leaf call was recorded.
	if repeatedGetter {
		if rebound, separate := a.receiverWrites(site); rebound || separate {
			return nil
		}

		return a.getterReturn(site, fsys)
	}

	if c.Category == CategoryObject {
		if guess := a.wireboxModel(c, site, fsys); guess != nil {
			return guess
		}

		if engine != "adobe" {
			return a.javaImport(c, site)
		}

		return nil
	}

	if c.Category == CategoryMethod {
		if declared, ok := methodMissingFrom(c.Reason); ok && len(site.Chain) == 0 && c.Variable != "" {
			if path := a.resolver.ConstructorFieldTarget(a.pr, c.Variable, declared); path != "" && a.visibleMethods(fsys, path, []string{c.Function}) {
				return inferred(ConfidenceLow, "constructor-argument", path, c.Variable+" declares "+declared+" but stores a required init argument", "Observed constructors pass a different component exposing "+c.Function+"()")
			}
		}

		if guess := a.factoryBean(c, site, fsys); guess != nil {
			return guess
		}

		if guess := a.hibernateDialect(c, site); guess != nil {
			return guess
		}

		if engine != "lucee" {
			if guess := a.dbInfoFallback(c, site); guess != nil {
				return guess
			}
		}

		return a.bareInference(c, site, fsys)
	}

	if c.Category != CategoryVariable || c.Variable == "" {
		return nil
	}

	if engine != "lucee" {
		if guess := a.queryLabels(site); guess != nil {
			return guess
		}
	}

	if engine != "adobe" {
		if guess := a.storageItem(site); guess != nil {
			return guess
		}
	}

	return a.inferReceiver(c, site, fsys)
}

func (a *annotator) inferReceiver(c *Call, site *parser.CallSite, fsys vfs.FS) *Inference {
	if guess := a.nestedCallback(site, fsys); guess != nil {
		return guess
	}

	if path := a.resolver.LocalFactoryField(a.pr, site, filepath.Dir(a.file)); path != "" && a.visibleMethods(fsys, path, []string{site.FuncName}) {
		return inferred(ConfidenceMedium, "factory-field", path, "Local callback returns a struct containing a constructed component", site.Variable+" exposes "+site.FuncName+"()")
	}

	rebound, separate := a.receiverWrites(site)
	if rebound {
		return nil
	}

	if separate {
		// A chained runtime signature depends only on this call. The
		// candidate list can pool methods of unrelated callback locals.
		if len(site.Chain) > 0 {
			return a.runtimeReceiver(site)
		}

		return nil
	}

	if guess := a.commandHelper(site); guess != nil {
		return guess
	}

	if guess := a.localDI(site, fsys); guess != nil {
		return guess
	}

	if guess := a.mxunitCase(site); guess != nil {
		return guess
	}

	if guess := a.controllerService(site); guess != nil {
		return guess
	}

	if guess := a.getterSource(c, site, fsys); guess != nil {
		return guess
	}

	if guess := a.runtimeReceiver(site); guess != nil {
		return guess
	}

	if guess := a.indexedLocal(site, fsys); guess != nil {
		return guess
	}

	if guess := a.collectionChoice(site, fsys); guess != nil {
		return guess
	}

	if guess := a.watchElement(site); guess != nil {
		return guess
	}

	if guess := a.javaPath(site); guess != nil {
		return guess
	}

	if len(site.Chain) != 0 {
		if guess := a.javaChain(site); guess != nil {
			return guess
		}

		return a.getterReturn(site, fsys)
	}

	methods := a.receiverMethods(site)
	// Keep the direct hop of a failed chain out of single-name guesses too.
	if len(methods) == 1 {
		for i := range a.calls {
			s := &a.calls[i]
			if s.Line == site.Line && s.Caller == site.Caller && s.Variable == site.Variable && len(s.Chain) > 0 && strings.EqualFold(parser.CallHopName(s.Chain[0]), site.FuncName) {
				return nil
			}
		}
	}

	if c.CandidateCount == 0 {
		if c.MethodEvidence.SourceDeclarations != 0 {
			return nil
		}

		if family := nativetype.Guess(methods); family != "" {
			if len(methods) == 1 {
				return inferred(ConfidenceLow, "native-name", family, describeMethods(methods), "Only one observed method")
			}

			return inferred(ConfidenceHigh, "native-methods", family, describeMethods(methods))
		}

		return nil
	}

	candidate := a.preferredSource(c)
	if candidate == nil || !a.visibleMethods(fsys, candidate.File, methods) {
		return nil
	}

	target := candidate.File
	level, policy := ConfidenceLow, "sole-receiver"

	switch {
	case c.CandidateCount > 1:
		level, policy = ConfidenceMedium, "ranked-name"
		if candidate.Confidence != ConfidenceMedium {
			level, policy = ConfidenceLow, "nearby-receiver"
		}
	case len(methods) > 1:
		level, policy = ConfidenceHigh, "receiver-methods"
	case nameAffinity(receiverName(site), target):
		level, policy = ConfidenceMedium, "receiver-name"

		scope, _, _ := strings.Cut(strings.ToLower(c.Variable), ".")
		switch scope {
		case "application", "request", "variables", "this", "rc", "prc":
			level, policy = ConfidenceHigh, "scoped-name"
		}
	}

	return inferred(level, policy, target, candidate.Basis...)
}

// The ranker sorts a unique name match first. Proximity alone only
// distinguishes a single sibling from declarations outside the directory.
func (a *annotator) preferredSource(c *Call) *Candidate {
	if len(c.Candidates) == 0 {
		return nil
	}

	first := c.Candidates[0]
	if c.CandidateCount == 1 || first.Confidence == ConfidenceMedium {
		return &first
	}

	if len(c.Candidates) == c.CandidateCount && distance(a.file, first.File) == 0 {
		for _, other := range c.Candidates[1:] {
			if distance(a.file, other.File) == 0 {
				return nil
			}
		}

		first.Basis = append([]string{"Only candidate beside the caller"}, first.Basis...)

		return &first
	}

	return nil
}

func (a *annotator) bareInference(c *Call, site *parser.CallSite, fsys vfs.FS) *Inference {
	if openWorldPolicy(c) != "runtime-function-mixin" || len(site.Chain) > 0 {
		return nil
	}

	if guess := a.interceptorHelper(site, fsys); guess != nil {
		return guess
	}

	if guess := a.commandHelper(site); guess != nil {
		return guess
	}

	candidate := a.preferredSource(c)
	if candidate == nil {
		candidate = soleImplementation(fsys, c)
	}

	if candidate == nil || !a.visibleMethods(fsys, candidate.File, []string{c.Function}) {
		return nil
	}

	return inferred(ConfidenceLow, "bare-source", candidate.File, append([]string{"No verified import, mixin or inheritance link"}, candidate.Basis...)...)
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
			return inferred(ConfidenceMedium, "engine-fallback", "Adobe ColdFusion DBInfo."+method, "Lucee and Railo branches return before the engine call", "A sibling DBInfo.cfc may shadow the runtime component")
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

	return inferred(ConfidenceHigh, "java-return", "java.nio.file.Path", "java.io.File.toPath() passed to "+site.Caller, "Path.register() and Path.toFile()")
}

// Distinguish replacement of the same receiver from a local declared
// in a separate callback. Unscoped writes can mutate captured variables.
func (a *annotator) receiverWrites(site *parser.CallSite) (rebound, separate bool) {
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
			if w.Local && site.HasSpan && a.pr.OutsideDeclaringClosure(w.At, int(site.StartByte)) {
				separate = true

				continue
			}

			count++
			if count > 1 || strings.HasPrefix(receiver, "arguments.") {
				return true, separate
			}
		}
	}

	return false, separate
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

// Interface declarations describe the API but supply no bare function body.
// Never break a tie when the list was truncated or an owner is unknown.
func soleImplementation(fsys vfs.FS, c *Call) *Candidate {
	if len(c.Candidates) < 2 || len(c.Candidates) != c.CandidateCount {
		return nil
	}

	var impl *Candidate

	for _, candidate := range c.Candidates {
		data, err := fsys.ReadFile(candidate.File)
		if err != nil {
			return nil
		}

		header, ok := parser.ComponentOutline(string(data))
		if !ok {
			return nil
		}

		if header.IsInterface {
			continue
		}

		if impl != nil {
			return nil
		}

		impl = &candidate
	}

	if impl != nil {
		impl.Basis = append([]string{"All other candidates are interfaces"}, impl.Basis...)
	}

	return impl
}
