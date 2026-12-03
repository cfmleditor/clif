package mcp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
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

func TestReadBoundedLineBoundaries(t *testing.T) {
	t.Run("exact_limit_with_newline", func(t *testing.T) {
		in := strings.Repeat("a", 63) + "\n"
		r := bufio.NewReaderSize(strings.NewReader(in), 16)

		got, err := readBoundedLine(r, 64)
		if err != nil {
			t.Fatalf("unexpected err = %v", err)
		}

		if string(got) != in {
			t.Fatalf("got len=%d, want %d", len(got), len(in))
		}
	})

	t.Run("eof_without_newline_within_limit", func(t *testing.T) {
		in := `{"ok":true}`
		r := bufio.NewReaderSize(strings.NewReader(in), 16)

		got, err := readBoundedLine(r, 64)
		if !errors.Is(err, io.EOF) {
			t.Fatalf("err = %v, want io.EOF", err)
		}

		if string(got) != in {
			t.Fatalf("got = %q, want %q", string(got), in)
		}
	})

	t.Run("eof_without_newline_exceeds_limit", func(t *testing.T) {
		in := strings.Repeat("b", 80)
		r := bufio.NewReaderSize(strings.NewReader(in), 16)

		_, err := readBoundedLine(r, 64)
		if !errors.Is(err, errLineTooLong) {
			t.Fatalf("err = %v, want errLineTooLong", err)
		}
	})
}

func TestServerServeRecoversAfterOversizedLine(t *testing.T) {
	srv := &Server{Name: "test", Version: "0.0.1"}

	var out bytes.Buffer

	in := strings.Repeat("x", maxMCPLineBytes+16) + "\n" +
		`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"

	if err := srv.Serve(strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve err = %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %d: %q", len(lines), out.String())
	}

	if !strings.Contains(lines[0], "request line exceeds maximum size") {
		t.Fatalf("first response = %q, want line-too-long error", lines[0])
	}

	if !strings.Contains(lines[1], `"id":1`) || strings.Contains(lines[1], `"error"`) {
		t.Fatalf("second response = %q, want valid ping response", lines[1])
	}
}
