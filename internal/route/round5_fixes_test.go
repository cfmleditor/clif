package route

import (
	"path/filepath"
	"testing"
)

func TestRound5_StringsInCallSkipsCommentsAndDoubledQuotes(t *testing.T) {
	t.Parallel()

	// Comment with unmatched quote and paren, plus CFML doubled-quote escape.
	content := `setView( /* don't close ) */ "it""s/main", // comment ' )` + "\n" + ` "other" )`
	open := len("setView")

	spans, end, ok := stringsInCall(content, open)
	if !ok {
		t.Fatalf("stringsInCall failed on comments + doubled quotes")
	}

	if end != len(content) {
		t.Fatalf("end = %d, want %d", end, len(content))
	}

	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2: %+v", len(spans), spans)
	}

	if got := content[spans[0].start:spans[0].end]; got != `it""s/main` {
		t.Fatalf("first string = %q, want %q", got, `it""s/main`)
	}

	if got := content[spans[1].start:spans[1].end]; got != "other" {
		t.Fatalf("second string = %q, want %q", got, "other")
	}
}

func TestRound5_SkipSpaceAndCommentsUnclosedBlockAtEOF(t *testing.T) {
	t.Parallel()

	src := "/* unclosed comment"

	idx, _ := skipSpaceAndComments(src, 0, 1)
	if idx != len(src) {
		t.Fatalf("skipSpaceAndComments returned %d, want %d (EOF)", idx, len(src))
	}
}

func TestRound5_LayoutSkipsOutOfRootModuleDir(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "ws")
	outside := filepath.Join(t.TempDir(), "external_mod")

	var queried []string

	r := &Resolver{
		Roots: []string{root},
		Lookups: Lookups{
			ModuleDirs: func(_, _ string) []string { return []string{outside} },
			FindFile: func(rel string) string {
				queried = append(queried, rel)

				return ""
			},
		},
	}

	if _, ok := r.layout(filepath.Join(root, "handlers", "Main.cfc"), "Main", 0, 4, "mod"); ok {
		t.Fatal("expected layout lookup to return false")
	}

	for _, q := range queried {
		if q == "/layouts/Main.cfm" {
			t.Fatalf("layout queried invalid absolute-like path %q", q)
		}
	}
}
