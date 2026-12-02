package lex

import (
	"reflect"
	"testing"
)

func TestScanWordAndIsWordIdent(t *testing.T) {
	if end, ok := ScanWord("foo_123+bar", 0); !ok || end != 7 {
		t.Fatalf("ScanWord = (%d, %v), want (7, true)", end, ok)
	}

	if end, ok := ScanWord("123abc", 0); ok || end != 0 {
		t.Fatalf("ScanWord on digit = (%d, %v), want (0, false)", end, ok)
	}

	for _, tc := range []struct {
		s    string
		want bool
	}{
		{"", false},
		{"_x1", true},
		{"Foo", true},
		{"1a", false},
		{"a.b", false},
		{"a$", false},
	} {
		if got := IsWordIdent(tc.s); got != tc.want {
			t.Errorf("IsWordIdent(%q) = %v, want %v", tc.s, got, tc.want)
		}
	}
}

func TestMatchWordFoldAtAndWordOccurrences(t *testing.T) {
	if end, ok := MatchWordFoldAt("SELECT * FROM t", 0, "select"); !ok || end != 6 {
		t.Fatalf("MatchWordFoldAt = (%d, %v), want (6, true)", end, ok)
	}

	if _, ok := MatchWordFoldAt("SELECTED", 0, "select"); ok {
		t.Fatal("MatchWordFoldAt matched prefix of longer word")
	}

	got := WordOccurrences("foo FOO barfoo foo_1 (Foo)", "foo")
	want := [][]int{{0, 3}, {4, 7}, {22, 25}}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("WordOccurrences = %v, want %v", got, want)
	}
}

func TestClosingQuote(t *testing.T) {
	for _, tc := range []struct {
		s    string
		i    int
		want int
	}{
		{`"hello"`, 0, 6},
		{`"a""b"`, 0, 5},
		{`'it''s' rest`, 0, 6},
		{`"unclosed`, 0, -1},
		{`x="ok"`, 2, 5},
	} {
		if got := ClosingQuote(tc.s, tc.i); got != tc.want {
			t.Errorf("ClosingQuote(%q, %d) = %d, want %d", tc.s, tc.i, got, tc.want)
		}
	}
}

func TestNormalizeLineBreaksBytes(t *testing.T) {
	lf := []byte("a\nb\nc\n")
	if got := NormalizeLineBreaksBytes(lf); &got[0] != &lf[0] {
		t.Fatal("LF-only input was copied")
	}

	crlf := []byte("a\r\nb\r\nc\r\n")
	if got := NormalizeLineBreaksBytes(crlf); &got[0] != &crlf[0] {
		t.Fatal("CRLF-only input was copied")
	}

	bare := []byte("a\r\nb\rc\r")

	got := NormalizeLineBreaksBytes(bare)
	if string(got) != "a\r\nb\nc\n" {
		t.Fatalf("NormalizeLineBreaksBytes = %q, want %q", got, "a\r\nb\nc\n")
	}

	if string(bare) != "a\r\nb\rc\r" {
		t.Fatal("NormalizeLineBreaksBytes mutated caller slice")
	}
}
