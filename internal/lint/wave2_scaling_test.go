package lint

import (
	"strings"
	"testing"
	"time"
)

func TestFindArrowParamLParensLinearAndExact(t *testing.T) {
	const depth = 5000

	var b strings.Builder

	b.WriteString(strings.Repeat("(", depth))
	b.WriteString("(a, b) => a + b")
	b.WriteString(strings.Repeat(")", depth))

	toks := scanCFMLScriptTokens(b.String())

	start := time.Now()
	got := findArrowParamLParens(toks)
	elapsed := time.Since(start)

	if len(got) != 1 || !got[depth] {
		t.Fatalf("findArrowParamLParens = %v, want only index %d", got, depth)
	}

	if elapsed > 1*time.Second {
		t.Fatalf("findArrowParamLParens took %v for depth %d; expected O(T)", elapsed, depth)
	}
}

func TestScanQueryBodyHashesLinearWithSQLComparisons(t *testing.T) {
	const comparisons = 4000

	var b strings.Builder

	b.WriteString("<cfquery name=\"q\">\nSELECT * FROM t WHERE 1 = 1")

	for range comparisons {
		b.WriteString(" AND a < b")
	}

	b.WriteString(" AND id = #unsafeId#\n</cfquery>\n")

	fc := &FileContext{Path: "test.cfm", Content: []byte(b.String())}

	start := time.Now()
	issues := checkCFQueryParamReq(fc)
	elapsed := time.Since(start)

	if len(issues) != 1 {
		t.Fatalf("expected 1 issue for #unsafeId#, got %d", len(issues))
	}

	if elapsed > 2*time.Second {
		t.Fatalf("checkCFQueryParamReq took %v on %d SQL '<' comparisons; expected linear scaling", elapsed, comparisons)
	}
}
