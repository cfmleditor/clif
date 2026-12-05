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

func TestArgTypesMalformedTrailingArrayBracketDoesNotPanic(_ *testing.T) {
	_ = argTypes("([)V")
	_ = argTypes("(Ljava/lang/String)V")
}
