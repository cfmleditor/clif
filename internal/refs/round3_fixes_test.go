package refs

import (
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/uri"
)

func TestNamedCallsStaticBracketAndEmptyReceiver(t *testing.T) {
	src := `component {
	function run() {
		LDEV0255.Test::["f"]();
		getFoo()["g"]();
		svc["h"]();
	}
}`
	file := "/app/A.cfc"
	pr := parser.Parse(uri.File(file), src)
	calls := NamedCalls(file, pr)

	if len(calls) != 2 {
		t.Fatalf("expected 2 named calls (LDEV0255.Test::f and svc.h), got %d: %+v", len(calls), calls)
	}

	if calls[0].FuncName != "f" || calls[0].Component != "LDEV0255.Test" || calls[0].Variable != "" {
		t.Errorf("calls[0] = %+v, want Component=LDEV0255.Test FuncName=f", calls[0])
	}

	if calls[1].FuncName != "h" || calls[1].Variable != "svc" {
		t.Errorf("calls[1] = %+v, want Variable=svc FuncName=h", calls[1])
	}
}
