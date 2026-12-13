package main

import (
	"bytes"
	"testing"
)

func TestLineStartsAllocation(t *testing.T) {
	src := bytes.Repeat([]byte("abc\r\n"), 2000)

	var starts []int

	allocs := testing.AllocsPerRun(10, func() { starts = buildLineStarts(src) })
	if allocs > 1 {
		t.Fatalf("line index allocated %.1f times", allocs)
	}

	if len(starts) != 2001 || starts[2000] != len(src) || lineAtStarts(src, starts, 2000) != "" {
		t.Fatal("lost trailing line")
	}
}
