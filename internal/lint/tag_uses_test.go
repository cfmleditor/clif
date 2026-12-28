package lint

import (
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/parser"
)

// A bracket left open while a call is typed runs to the end of the text, which
// ends the statement: reading on from there never stopped.
func TestAnOpenBracketEndsAScriptTagStatement(t *testing.T) {
	for _, src := range []string{`http url=foo( "x";`, "http url={ a: [ 1", `cookie name="a" value=f( g(`} {
		done := make(chan int)

		go func() { done <- len(tagStatements(parser.Region{Kind: parser.RegionScript, Text: src})) }()

		select {
		case n := <-done:
			if n != 1 {
				t.Errorf("%s: %d tag statements, want 1", src, n)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: still reading after five seconds", src)
		}
	}
}
