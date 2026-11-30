package lex

import "strconv"

// IsStrayControl reports whether c is a C0 control character that has no
// place in CFML source: any byte below 0x20 but tab, line feed, form feed and
// carriage return. A NUL is the usual one, an editor writing the character
// itself where the code meant the escape \u0000; tree-sitter then reports a
// parse error at the enclosing element, often far above it, and file and git
// call the page binary.
func IsStrayControl(c byte) bool {
	return c < 0x20 && c != '\t' && c != '\n' && c != '\f' && c != '\r'
}

// StrayControl is the offset of the first byte of s that IsStrayControl
// accepts, or -1 when there is none.
func StrayControl[T string | []byte](s T) int {
	for i := range len(s) {
		if IsStrayControl(s[i]) {
			return i
		}
	}

	return -1
}

// ControlName names control character c for a message: "NUL byte (U+0000)",
// or "control character U+001B".
func ControlName(c byte) string {
	if c == 0 {
		return "NUL byte (U+0000)"
	}

	return "control character " + codePoint(c)
}

// ControlEscapes is how control character c is written as an escape:
// "\u0000 in JavaScript, Chr(0) in CFML".
func ControlEscapes(c byte) string {
	hex := strconv.FormatInt(int64(c)+0x10000, 16)[1:]

	return `\u` + hex + " in JavaScript, Chr(" + strconv.Itoa(int(c)) + ") in CFML"
}

func codePoint(c byte) string {
	return "U+" + string([]byte{'0', '0', hexDigit(c >> 4), hexDigit(c & 0xF)})
}

func hexDigit(n byte) byte {
	if n < 10 {
		return '0' + n
	}

	return 'A' + n - 10
}

// StrayControlHint explains a parse error in s that a stray control character
// may have caused: "the file contains a NUL byte (U+0000) at line 1153, column
// 52", 1-based, the column in bytes. It is empty when s holds none. A line
// ends at \n, \r\n or a bare \r, as the Language Server Protocol counts them.
//
// It reads the whole text, so call it only once a parse error is being
// reported, never on the path every clean file takes.
func StrayControlHint[T string | []byte](s T) string {
	at := StrayControl(s)
	if at < 0 {
		return ""
	}

	line, start := 1, 0

	for i := range at {
		switch s[i] {
		case '\n':
			line++
			start = i + 1
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				continue
			}

			line++
			start = i + 1
		}
	}

	return "the file contains a " + ControlName(s[at]) + " at line " + strconv.Itoa(line) + ", column " + strconv.Itoa(at-start+1)
}
