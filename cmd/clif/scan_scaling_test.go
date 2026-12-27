package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/testutil"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/cfmleditor/clif/internal/language"
)

func TestLineAtStartsExactAndFast(t *testing.T) {
	src := []byte("  first line  \r\nsecond line\n\tthird")
	starts := buildLineStarts(src)

	cases := []struct {
		row  int
		want string
	}{
		{0, "first line"},
		{1, "second line"},
		{2, "third"},
		{3, ""},
	}

	for _, tc := range cases {
		if got := lineAtStarts(src, starts, tc.row); got != tc.want {
			t.Fatalf("lineAtStarts(row=%d) = %q, want %q", tc.row, got, tc.want)
		}
	}

	// Scaling check: 8x input size should scale roughly linearly (not ~64x).
	smallSrc := []byte(strings.Repeat("function ( ) {{{ \n", 250))
	largeSrc := []byte(strings.Repeat("function ( ) {{{ \n", 2000))

	smallTree := language.Parse(language.CFScript, smallSrc, nil)
	defer smallTree.Close()

	largeTree := language.Parse(language.CFScript, largeSrc, nil)
	defer largeTree.Close()

	run := func(tree *sitter.Tree, src []byte) {
		if len(collectErrorNodes(nil, "bad.cfc", "cfscript", tree.RootNode(), &scanText{src: src}, 0)) == 0 {
			t.Fatalf("expected parse errors on malformed input")
		}
	}

	testutil.AssertCostRatio(t, "collectErrorNodes, 8x the input", 24, func() (small, large float64) {
		return testutil.NsPerRun(func() { run(smallTree, smallSrc) }), testutil.NsPerRun(func() { run(largeTree, largeSrc) })
	})
}

func TestScanFilesParallelMatchesSequentialOrder(t *testing.T) {
	dir := t.TempDir()

	var files []string

	for i := range 24 {
		p := filepath.Join(dir, fmt.Sprintf("f%02d.cfc", i))

		src := "component { function ok() { return 1; } }\n"
		if i%3 == 0 {
			src = fmt.Sprintf("component { function bad%d( { }\n", i)
		}

		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}

		files = append(files, p)
	}

	// Include a missing file to verify skip logging order too.
	missing := filepath.Join(dir, "zzz_missing.cfc")
	files = append(files, missing)

	var stderr bytes.Buffer

	got, _ := scanFiles(files, &stderr)

	var want []scanError

	for _, f := range files[:len(files)-1] {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}

		want = append(want, parseErrors(f, data)...)
	}

	if len(got) != len(want) {
		t.Fatalf("scanFiles returned %d errors, want %d", len(got), len(want))
	}

	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("error[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	if !strings.Contains(stderr.String(), "skip "+missing) {
		t.Fatalf("expected skip notice for %s, got %q", missing, stderr.String())
	}
}
