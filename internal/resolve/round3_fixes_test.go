package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/uri"
)

func TestProducerStatementBreakHandlesClosingBrace(t *testing.T) {
	toks := significantTokens("a = { x: 1 }\nb = 2")
	// toks: a = { x : 1 } b = 2
	// Index 6 is '}', index 7 is 'b'.
	if !producerStatementBreak(toks[6], toks[7]) {
		t.Fatal("expected line break after '}' before identifier to break statement")
	}

	toksElse := significantTokens("if (a) {\n}\nelse {\n}")
	for i := 1; i < len(toksElse); i++ {
		if toksElse[i-1].Kind == parser.TokRBrace && toksElse[i].Value == "else" {
			if producerStatementBreak(toksElse[i-1], toksElse[i]) {
				t.Fatal("did not expect '}' followed by 'else' to break statement")
			}
		}
	}
}

func TestLoopBodyEndElseBlockAndEOF(t *testing.T) {
	toks := significantTokens("for (x in items) if (ok) { a(); } else { b(); } after();")

	at := -1

	for i, tok := range toks {
		if tok.Value == "if" {
			at = i

			break
		}
	}

	end := loopBodyEnd(toks, at)
	if end < 0 || toks[end].Kind != parser.TokRBrace {
		t.Fatalf("loopBodyEnd for if/else = %d, want closing brace of else", end)
	}

	if end+1 >= len(toks) || toks[end+1].Value != "after" {
		t.Fatalf("token after loopBodyEnd = %v, want 'after'", toks[end+1])
	}

	eofToks := significantTokens("for (x in items) x.run()")
	for i, tok := range eofToks {
		if tok.Kind == parser.TokRParen {
			if got := loopBodyEnd(eofToks, i+1); got != len(eofToks)-1 {
				t.Fatalf("loopBodyEnd at EOF = %d, want %d", got, len(eofToks)-1)
			}

			break
		}
	}
}

func TestReturnExprDepthAndScriptAngles(t *testing.T) {
	toks := significantTokens("return arr.filter(function(x) { return x > 0; });")

	expr := returnExpr(toks, 1, len(toks))
	if got := expr[len(expr)-1].Kind; got != parser.TokRParen {
		t.Fatalf("returnExpr truncated nested closure: last token = %v", got)
	}

	cmpToks := significantTokens("return a > 0 ? foo : bar;")

	cmpExpr := returnExpr(cmpToks, 1, len(cmpToks))
	if len(cmpExpr) != 7 {
		t.Fatalf("returnExpr truncated script comparison: got %d tokens, want 7", len(cmpExpr))
	}

	tagToks := significantTokens("<cfreturn x />")

	tagExpr := returnExpr(tagToks, 2, len(tagToks))
	if len(tagExpr) != 1 || tagExpr[0].Value != "x" {
		t.Fatalf("returnExpr for <cfreturn x /> = %v, want [x]", tagExpr)
	}
}

func TestScriptExitGuardSingleLineAndEnclosingBrace(t *testing.T) {
	if !scriptExitGuard("if (", ")\nabort\nx.go()") {
		t.Fatal("expected bare abort on single-line guard to protect following line")
	}

	if !scriptExitGuard("if (", ")\nrethrow\nx.go()") {
		t.Fatal("expected bare rethrow on single-line guard to protect following line")
	}

	if scriptExitGuard("if (", ") return }\nx.go()") {
		t.Fatal("guard inside closed block must not protect code outside the block")
	}
}

func TestDefaultedCollectionParamsNotTreatedAsFreshLocals(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Foo.cfc": `component { function ping() {} }`,
		"Use.cfc": `component {
			function takeStruct(struct bag = {}) {
				bag.a = new Foo();
				bag.other.anything();
			}
			function takeArray(array rows = []) {
				rows.append(new Foo());
				return rows;
			}
			function useReturned() {
				var r = takeArray();
				r[1].anything();
			}
		}`,
	})

	reasons := reasonsWith(t, &Resolver{}, dir, "Use.cfc")
	if reason := reasons["bag.other.anything"]; strings.Contains(reason, "Foo") {
		t.Fatalf("defaulted struct parameter was falsely narrowed to Foo: %s", reason)
	}

	if reason := reasons["r[1].anything"]; strings.Contains(reason, "Foo") {
		t.Fatalf("defaulted array parameter was falsely narrowed to Foo: %s", reason)
	}
}

func TestOnlyReturnedLocalRequiresDot(t *testing.T) {
	toks := significantTokens("return local + rows;")
	if got := onlyReturnedLocal(toks); got != "" {
		t.Fatalf("onlyReturnedLocal(%q) = %q, want empty", "return local + rows;", got)
	}

	dotToks := significantTokens("return local.rows;")
	if got := onlyReturnedLocal(dotToks); got != "rows" {
		t.Fatalf("onlyReturnedLocal(%q) = %q, want rows", "return local.rows;", got)
	}
}

func TestUnboundChainHopDoesNotMatchGlobalBuiltinOnThis(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"A.cfc": `component {
			function run() {
				this.structNew().nope();
			}
		}`,
	})

	reasons := reasonsWith(t, &Resolver{}, dir, "A.cfc")
	if reason, found := reasons["structNew.nope"]; !found || !strings.Contains(reason, "not found") {
		t.Fatalf("expected this.structNew().nope() to be unresolved when structNew is not declared on component, got %v", reasons)
	}
}

func TestCallIsToFollowsChainOnComponentAndThis(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Helper.cfc": `component {
			function work(arg) {}
		}`,
		"Service.cfc": `component {
			Helper function getHelper() { return new Helper(); }
			function work(arg) {}
			function run() {
				this.getHelper().work(1);
				new Service().getHelper().work(2);
			}
		}`,
	})

	idx := index.New()
	r := &Resolver{FS: vfs.OS{}, Index: idx, WorkspaceFolders: []string{dir}}

	for _, name := range []string{"Helper.cfc", "Service.cfc"} {
		p := filepath.Join(dir, name)
		u := uri.File(p)

		src, err := r.readText(p)
		if err != nil {
			t.Fatal(err)
		}

		idx.IndexParsed(u, src, r.ParseFile(p, src, IndexSpec()))
	}

	svcPath := filepath.Join(dir, "Service.cfc")
	helperPath := filepath.Join(dir, "Helper.cfc")
	svcFD := idx.FunctionInFile(uri.File(svcPath), "work")
	helperFD := idx.FunctionInFile(uri.File(helperPath), "work")
	svcSrc, _ := r.readText(svcPath)
	hpr := r.ParseFile(svcPath, svcSrc, BatchSpec())

	var workCalls []parser.CallSite

	for _, c := range hpr.AllCalls() {
		if c.FuncName == "work" {
			workCalls = append(workCalls, c)
		}
	}

	if len(workCalls) != 2 {
		t.Fatalf("expected 2 work() calls, got %d", len(workCalls))
	}

	for i := range workCalls {
		c := &workCalls[i]
		if ours, known := r.callIsTo(c, hpr, svcPath, svcFD, svcPath, dir, lookupCtx{}); ours || !known {
			t.Errorf("call %d (%q): callIsTo(Service.work) = (%v, %v), want (false, true)", i, c.Text, ours, known)
		}

		if ours, known := r.callIsTo(c, hpr, svcPath, helperFD, helperPath, dir, lookupCtx{}); !ours || !known {
			t.Errorf("call %d (%q): callIsTo(Helper.work) = (%v, %v), want (true, true)", i, c.Text, ours, known)
		}
	}
}

func TestWireBoxIDsDeduplicatesCaseInsensitively(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"config/WireBox.cfc": `component {
			function configure() {
				map("userService").to("models.CustomUserService");
			}
		}`,
		"models/UserService.cfc":       `component {}`,
		"models/CustomUserService.cfc": `component {}`,
	})

	idx := index.New()
	r := &Resolver{FS: vfs.OS{}, Index: idx, WorkspaceFolders: []string{dir}}

	for _, rel := range []string{"config/WireBox.cfc", "models/UserService.cfc", "models/CustomUserService.cfc"} {
		p := filepath.Join(dir, rel)
		u := uri.File(p)
		src, _ := r.readText(p)
		idx.IndexParsed(u, src, r.ParseFile(p, src, IndexSpec()))
	}

	ids := r.WireBoxIDs()
	if _, dup := ids["UserService"]; dup {
		t.Fatalf("expected binder mapping 'userService' to replace auto-mapped 'UserService', got %v", ids)
	}

	if got := filepath.Base(ids["userService"]); got != "CustomUserService.cfc" {
		t.Fatalf("ids[userService] = %q, want CustomUserService.cfc", got)
	}
}
