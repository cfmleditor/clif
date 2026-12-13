package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// A single write in the caller must precede the use. Reject even a later
// replacement because a callback may run after its enclosing code.
func (a *annotator) flowWrite(site *parser.CallSite, name string, before int) *parser.Assignment {
	scope := a.pr.FuncScopeAt(int(site.Line))
	writes := a.pr.Assignments()

	var found *parser.Assignment

	for i := range writes {
		w := &writes[i]
		if scope.Start >= 0 && (w.Line < scope.Start || w.Line > scope.End) {
			continue
		}

		target := strings.TrimPrefix(strings.ToLower(w.Target), "local.")
		if !strings.EqualFold(target, name) {
			continue
		}

		if found != nil || w.At >= before || w.Value[1] > before {
			return nil
		}

		found = w
	}

	return found
}

// IKHandlerCache can store an IKStorageValue or a serialized byte array.
// Only suggest the object form when the cache key follows Lucee's session
// storage convention and the access follows the map returned by getValue.
func (a *annotator) storageItem(site *parser.CallSite) *Inference {
	if site.Caller != "" || len(site.Chain) < 1 || len(site.Chain) > 2 || site.StartByte >= site.EndByte || uint64(site.EndByte) > uint64(len(a.pr.Content)) {
		return nil
	}

	first, ok := parser.CallExpression(site.Chain[0])
	if !ok || evidenceTokens(first) != evidenceTokens("getValue()") {
		return nil
	}

	get := a.pr.Content[site.StartByte:site.EndByte]
	target := "java.util.Map.get"

	if len(site.Chain) == 2 {
		if evidenceTokens(get) != evidenceTokens("getValue()") {
			return nil
		}

		get, ok = parser.CallExpression(site.Chain[1])
		if !ok {
			return nil
		}

		target = "lucee.runtime.type.scope.storage.IKStorageScopeItem.getValue"
	}

	scan := parser.NewScriptScanner(get)
	if !strings.EqualFold(scan.NextSkipComments().Value, "get") || scan.NextSkipComments().Value != "(" || scan.NextSkipComments().Kind != parser.TokIdent || scan.NextSkipComments().Value != ")" || scan.NextSkipComments().Kind != parser.TokEOF {
		return nil
	}

	value := a.flowWrite(site, site.Variable, int(site.StartByte))
	if value == nil || value.Op != parser.AssignSet {
		return nil
	}

	sc := parser.NewScriptScanner(value.ValueText(a.pr.Content))
	for _, token := range []string{"cacheGet", "(", "id", "="} {
		if !strings.EqualFold(sc.NextSkipComments().Value, token) {
			return nil
		}
	}

	id := sc.NextSkipComments()
	if id.Kind != parser.TokIdent {
		return nil
	}

	end := sc.NextSkipComments()
	if end.Value == "," {
		if !strings.EqualFold(sc.NextSkipComments().Value, "cacheName") || sc.NextSkipComments().Value != "=" || sc.NextSkipComments().Kind != parser.TokString {
			return nil
		}

		end = sc.NextSkipComments()
	}

	if end.Value != ")" || sc.NextSkipComments().Kind != parser.TokEOF {
		return nil
	}

	key := a.flowWrite(site, id.Value, value.At)
	if key == nil || key.Op != parser.AssignSet || evidenceTokens(key.ValueText(a.pr.Content)) != evidenceTokens(`uCase("lucee-storage:session:" & cfid & ":" & application.applicationName)`) {
		return nil
	}

	return inferred(ConfidenceMedium, "lucee-storage", target, "cacheGet uses the Lucee session storage key", "IKStorageValue.getValue() maps keys to IKStorageScopeItem", "Cache serialization format unverified")
}

// Match a braced for-in loop and ensure the call is still inside its body.
func (a *annotator) loopSource(site *parser.CallSite, name string, before int) (source, body string) {
	w := a.flowWrite(site, name, before)
	if w == nil || w.Op != parser.AssignForIn {
		return "", ""
	}

	sc := parser.NewScriptScanner(a.pr.Content[w.At:])
	if !strings.EqualFold(sc.NextSkipComments().Value, name) || !strings.EqualFold(sc.NextSkipComments().Value, "in") {
		return "", ""
	}

	start := sc.PeekSkipComments().Offset
	for {
		t := sc.NextSkipComments()
		if t.Kind == parser.TokEOF || w.At+t.Offset >= before {
			return "", ""
		}

		if t.Value != ")" || sc.PeekSkipComments().Value != "{" {
			continue
		}

		open := sc.NextSkipComments()

		depth := 1
		for depth > 0 {
			b := sc.NextSkipComments()
			if b.Kind == parser.TokEOF {
				return "", ""
			}

			switch b.Value {
			case "{":
				depth++
			case "}":
				depth--
				if depth == 0 && w.At+b.Offset > int(site.StartByte) {
					return a.pr.Content[w.At+start : w.At+t.Offset], a.pr.Content[w.At+open.Offset : w.At+b.Offset]
				}
			}
		}

		return "", ""
	}
}

func (a *annotator) watchElement(site *parser.CallSite) *Inference {
	if site.Caller == "" || len(site.Chain) != 0 || site.StartByte >= site.EndByte || uint64(site.EndByte) > uint64(len(a.pr.Content)) {
		return nil
	}

	method := strings.ToLower(site.FuncName)
	if method != "context" && method != "kind" && method != "name" && method != "topath" {
		return nil
	}

	if evidenceTokens(a.pr.Content[site.StartByte:site.EndByte]) != evidenceTokens(method+"()") {
		return nil
	}

	name := site.Variable
	before := int(site.StartByte)
	target := "java.nio.file.WatchEvent"

	if method == "name" {
		w := a.flowWrite(site, name, before)
		if w == nil || w.Op != parser.AssignSet {
			return nil
		}

		expr := w.ValueText(a.pr.Content)
		sc := parser.NewScriptScanner(expr)

		first := sc.NextSkipComments()
		if first.Kind != parser.TokIdent || evidenceTokens(expr) != evidenceTokens(first.Value+".kind()") {
			return nil
		}

		name = first.Value
		before = w.At
		target += ".Kind"
	}

	source, body := a.loopSource(site, name, before)
	if source == "" {
		return nil
	}

	if method == "topath" {
		return a.listedFile(site, source)
	}

	sc := parser.NewScriptScanner(source)
	if !strings.EqualFold(sc.NextSkipComments().Value, "arguments") || sc.NextSkipComments().Value != "." || sc.NextSkipComments().Kind != parser.TokIdent || evidenceTokens(source[sc.PeekSkipComments().Offset:]) != evidenceTokens(".pollEvents()") {
		return nil
	}

	tokens := evidenceTokens(body)

	writes := a.pr.Assignments()
	for i := range writes {
		w := &writes[i]
		if w.At >= before || w.Op != parser.AssignSet || !strings.HasPrefix(strings.ToLower(w.Target), "variables.") || !strings.Contains(tokens, "\x00"+evidenceTokens(w.Target+".OVERFLOW")) {
			continue
		}

		if evidenceTokens(w.ValueText(a.pr.Content)) == evidenceTokens(`createObject("java","java.nio.file.StandardWatchEventKinds")`) {
			return inferred(ConfidenceMedium, "java-watch", target, "Loop iterates WatchKey.pollEvents()", "Component loads StandardWatchEventKinds", "Runtime key type unverified")
		}
	}

	return nil
}

func (a *annotator) listedFile(site *parser.CallSite, source string) *Inference {
	sc := parser.NewScriptScanner(source)

	name := sc.NextSkipComments()
	if name.Kind != parser.TokIdent || sc.NextSkipComments().Kind != parser.TokEOF {
		return nil
	}

	loop := a.flowWrite(site, site.Variable, int(site.StartByte))
	if loop == nil {
		return nil
	}

	files := a.flowWrite(site, name.Value, loop.At)
	if files == nil || files.Op != parser.AssignSet {
		return nil
	}

	expr := files.ValueText(a.pr.Content)
	for i := range a.calls {
		c := &a.calls[i]
		if c.Caller == site.Caller && int(c.StartByte) >= files.Value[0] && int(c.StartByte) < files.Value[1] && evidenceTokens(expr) == evidenceTokens(c.Variable+".toFile().listFiles()") && a.javaPath(c) != nil {
			return inferred(ConfidenceMedium, "java-watch", "java.io.File", "Loop over Path.toFile().listFiles()", "Path argument inferred from Java File.toPath()")
		}
	}

	return nil
}
