package knownissues

import (
	"errors"
	"testing"
)

type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }

func TestRound4_WriteReturnsError(t *testing.T) {
	t.Parallel()

	want := errors.New("disk full")

	if err := Write(failingWriter{want}, []string{"header"}, []Row{{Path: "a.cfc", Line: 1, Message: "msg"}}); !errors.Is(err, want) {
		t.Fatalf("Write err = %v, want %v", err, want)
	}
}
