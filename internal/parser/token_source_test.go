package parser

import "testing"

// TestATokenIsItsSource: a token's text is the bytes it was read from, so that
// Offset+len(Value) is where it ends. A character outside ASCII and outside a
// string read as two bytes for each of its own, and a value over two lines
// holding one was cut past its end: the whole file went unscanned.
func TestATokenIsItsSource(t *testing.T) {
	src := "var x = a.b() é “c”\n .d( 1, 'ü' ) \xff + $e;"
	for _, tok := range tokenize(src) {
		if tok.Kind == TokEOF {
			break
		}

		end := tok.Offset + len(tok.Value)
		if end > len(src) || src[tok.Offset:end] != tok.Value {
			t.Errorf("token %q at %d is not the source there", tok.Value, tok.Offset)
		}
	}
}

// TestValueLineKeepsWhatIsWritten: joining a value's lines changes only the
// space between its tokens.
func TestValueLineKeepsWhatIsWritten(t *testing.T) {
	for value, want := range map[string]string{
		"a.b() é c\n.d()":         "a.b() é c.d()",
		"svc?.load(\n1 )":         "svc?.load( 1 )",
		"svc?.load( 1 )\n?.one()": "svc?.load( 1 )?.one()",
	} {
		src := "component { function f(){ x = " + value + "; } }"
		pr := Parse("file:///t.cfc", src)

		as := pr.Assignments()
		if len(as) != 1 {
			t.Fatalf("%q: read %d assignments, want 1", value, len(as))
		}

		got := as[0].ValueLine(src, len(src))
		if got != want {
			t.Errorf("%q: got %q, want %q", value, got, want)
		}
	}
}
