package parser

import (
	"strings"
	"testing"
)

func TestCFMLStringEnd(t *testing.T) {
	for in, want := range map[string]string{
		`"a" x`:          `"a"`,
		`'a''b' x`:       `'a''b'`,
		`"a##b" x`:       `"a##b"`,
		`"#f("x")#" x`:   `"#f("x")#"`,
		`"a#b" x`:        `"a#b"`,
		"\"two\nlines\"": "\"two\nlines\"",
		`"open`:          "",
	} {
		got := ""
		if end := CFMLStringEnd(in, 0); end >= 0 {
			got = in[:end]
		}

		if got != want {
			t.Errorf("CFMLStringEnd(%q) read %q, want %q", in, got, want)
		}
	}
}

func TestHashExprEndSaysWhenAStringRunsOverLines(t *testing.T) {
	for in, want := range map[string]bool{"#f('a',\n'b')#": false, "#f('a\nb')#": true} {
		if _, got := HashExprEnd(in, 0); got != want {
			t.Errorf("HashExprEnd(%q) multiline = %v", in, got)
		}
	}
}

func TestHashExprEnd(t *testing.T) {
	for in, want := range map[string]string{
		`#a# x`:               `#a#`,
		`#f("#")# x`:          `#f("#")#`,
		`#len(#x#)# y`:        `#len(#x#)#`,
		`#a <!--- # ---> # x`: `#a <!--- # ---> #`,
		`#open`:               "",
		`#f("open)#`:          "",
		`#` + strings.Repeat("a", hashAwareWindow) + `#`: "",
	} {
		got := ""
		if end, _ := HashExprEnd(in, 0); end >= 0 {
			got = in[:end+1]
		}

		if got != want {
			t.Errorf("HashExprEnd(%q) read %q, want %q", in, got, want)
		}
	}
}
