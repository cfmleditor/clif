package cfdebug

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalPathUnicodeCaseFoldDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	// U+0130 ('İ') expands from 2 bytes to 3 bytes under strings.ToLower.
	got := localPath("/İ/a.cfm", []PathMap{{Remote: "/İ/a.cfm", Local: dir}}, nil)
	if got != "" {
		t.Fatalf("unexpected match %q", got)
	}

	// Unnormalized remote path with // and backslashes maps cleanly.
	f := filepath.Join(dir, "index.cfm")
	if err := os.WriteFile(f, []byte("<cfoutput>ok</cfoutput>"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := localPath(`  /srv//www\index.cfm`, []PathMap{{Remote: "/srv/www/", Local: dir}}, nil); got != f {
		t.Fatalf("localPath = %q, want %q", got, f)
	}
}

func TestSMAPInputLineHugeRepeatIsConstantTime(t *testing.T) {
	sm := &smap{
		pfile: 1,
		lines: []smapLine{
			{in: 10, file: 1, rep: 2_000_000_000, out: 100, inc: 2},
			{in: 5, file: 1, rep: 1_000_000_000, out: 50, inc: 0},
		},
	}

	if got := sm.inputLine(100 + 2*500_000_000 + 1); got != 500_000_010 {
		t.Fatalf("inputLine(large) = %d, want 500000010", got)
	}

	if got := sm.inputLine(50); got != 5 {
		t.Fatalf("inputLine(inc=0) = %d, want 5", got)
	}

	if got := sm.inputLine(51); got != 0 {
		t.Fatalf("inputLine(inc=0 miss) = %d, want 0", got)
	}
}

func TestCompareCFDoesNotTreatNaNAsEqualToNumber(t *testing.T) {
	if compareCF("NaN", "5") == 0 {
		t.Fatal("compareCF(NaN, 5) == 0, want non-zero")
	}

	if compareCF("Inf", "5") == 0 {
		t.Fatal("compareCF(Inf, 5) == 0, want non-zero")
	}
}

func TestSMAPOverlappingRanges(t *testing.T) {
	text := "SMAP\nfoo.java\nCFML\n*S CFML\n*F\n+ 1 index.cfm\n/app/index.cfm\n*L\n10,20:100,1\n50,1:105,1\n*E\n"

	sm := parseSMAP(text)
	if sm == nil {
		t.Fatal("parseSMAP returned nil")
	}

	if got := sm.inputLine(110); got != 20 {
		t.Fatalf("inputLine(110) = %d, want 20", got)
	}
}

func TestParseConditionValidatesSingleTokenPath(t *testing.T) {
	// x==5 is a comparison with no spaces, which an expression allows; a
	// token that is neither a path nor an expression is still refused.
	for _, bad := range []string{"x==", "x[", "a b", "x==5)"} {
		if _, err := ParseCondition(bad); err == nil {
			t.Fatalf("ParseCondition(%q) succeeded", bad)
		}
	}
}

func TestParseBracketHandlesQuotedSpecialChars(t *testing.T) {
	segs, err := parsePath(`form["a]b\"c"]`)
	if err != nil {
		t.Fatalf("parsePath failed: %v", err)
	}

	if len(segs) != 2 || !segs[1].quoted || segs[1].name != `a]b"c` {
		t.Fatalf("segs = %+v", segs)
	}
}

func TestLocalPathRejectsDotDotTraversal(t *testing.T) {
	if got := localPath("../../etc/passwd", []PathMap{{Remote: "/", Local: "/tmp"}}, []string{"/tmp"}); got != "" {
		t.Fatalf("localPath traversal returned %q, want empty", got)
	}
}

func TestArgTypesMalformedTrailingArrayBracketDoesNotPanic(_ *testing.T) {
	_ = argTypes("([)V")
	_ = argTypes("(Ljava/lang/String)V")
}
