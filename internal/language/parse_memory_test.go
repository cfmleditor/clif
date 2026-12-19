package language

import (
	"runtime"
	"testing"
)

// A parse keeps nothing once its tree is closed. go-tree-sitter keeps whatever
// ParseWithOptions is given, for good, so the server grew with every file it
// parsed; this fails at about 70 bytes a parse.
func TestParsingKeepsNoMemory(t *testing.T) {
	src := []byte("<cfset a = 1>\n")

	heap := func() int64 {
		runtime.GC()
		runtime.GC()

		var m runtime.MemStats

		runtime.ReadMemStats(&m)

		return int64(m.HeapAlloc)
	}

	parse := func(times int) {
		for range times {
			tree := Parse(CFML, src, nil)
			if tree == nil {
				t.Fatal("no tree")
			}

			tree.Close()
		}
	}

	const (
		parses = 20_000
		slack  = 256 << 10
	)

	parse(1000)

	before := heap()

	parse(parses)

	if grown := heap() - before; grown > slack {
		t.Errorf("%d parses kept %dKB (%d bytes each)", parses, grown>>10, grown/parses)
	}
}
