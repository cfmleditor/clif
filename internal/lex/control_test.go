package lex

import "testing"

func TestIsStrayControl(t *testing.T) {
	for c := range 0x80 {
		want := c < 0x20 && c != '\t' && c != '\n' && c != '\f' && c != '\r'
		if got := IsStrayControl(byte(c)); got != want {
			t.Errorf("IsStrayControl(%#x) = %v, want %v", c, got, want)
		}
	}
}

// TestStrayControlHint: the first stray control character's line and byte
// column, with lines ended by \n, \r\n or a bare \r, as the LSP counts them.
func TestStrayControlHint(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"none", "a\tb\fc\r\nd\re\n", ""},
		{"LF", "one\ntwo \"\x00\"\n", "the file contains a NUL byte (U+0000) at line 2, column 6"},
		{"CRLF", "one\r\ntwo\r\n\x00", "the file contains a NUL byte (U+0000) at line 3, column 1"},
		{"bare CR", "one\rtwo\rx\x00", "the file contains a NUL byte (U+0000) at line 3, column 2"},
		{"first only", "\x1b\n\x00", "the file contains a control character U+001B at line 1, column 1"},
	} {
		if got := StrayControlHint(tc.src); got != tc.want {
			t.Errorf("%s: StrayControlHint = %q, want %q", tc.name, got, tc.want)
		}

		if got := StrayControlHint([]byte(tc.src)); got != tc.want {
			t.Errorf("%s: StrayControlHint([]byte) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestControlEscapes(t *testing.T) {
	if got, want := ControlEscapes(0x1f), `\u001f in JavaScript, Chr(31) in CFML`; got != want {
		t.Errorf("ControlEscapes(0x1f) = %q, want %q", got, want)
	}
}
