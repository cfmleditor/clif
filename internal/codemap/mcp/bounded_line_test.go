package mcp

import (
	"bufio"
	"errors"
	"strings"
	"testing"
)

func TestReadBoundedLineEnforcesLimitAndDrains(t *testing.T) {
	input := strings.Repeat("a", 128) + "\n" + `{"ok":true}` + "\n"
	r := bufio.NewReaderSize(strings.NewReader(input), 16)

	_, err := readBoundedLine(r, 64)
	if !errors.Is(err, errLineTooLong) {
		t.Fatalf("first line err = %v, want errLineTooLong", err)
	}

	line, err := readBoundedLine(r, 64)
	if err != nil {
		t.Fatalf("second line err = %v", err)
	}

	if got := strings.TrimSpace(string(line)); got != `{"ok":true}` {
		t.Fatalf("second line = %q, want %q", got, `{"ok":true}`)
	}
}
