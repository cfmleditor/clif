package jdwp

import (
	"errors"
	"testing"
)

func TestZeroReferenceTypeReturnsErrNullObject(t *testing.T) {
	t.Parallel()

	var c Conn

	if _, err := c.Signature(0); !errors.Is(err, ErrNullObject) {
		t.Fatalf("Signature(0): got %v, want ErrNullObject", err)
	}

	if _, err := c.Fields(0); !errors.Is(err, ErrNullObject) {
		t.Fatalf("Fields(0): got %v, want ErrNullObject", err)
	}

	if _, err := c.Methods(0); !errors.Is(err, ErrNullObject) {
		t.Fatalf("Methods(0): got %v, want ErrNullObject", err)
	}

	if _, err := c.StaticValues(0, nil); !errors.Is(err, ErrNullObject) {
		t.Fatalf("StaticValues(0): got %v, want ErrNullObject", err)
	}

	if _, err := c.Interfaces(0); !errors.Is(err, ErrNullObject) {
		t.Fatalf("Interfaces(0): got %v, want ErrNullObject", err)
	}

	if _, err := c.Superclass(0); !errors.Is(err, ErrNullObject) {
		t.Fatalf("Superclass(0): got %v, want ErrNullObject", err)
	}

	if _, err := c.LineTable(0, 1); !errors.Is(err, ErrNullObject) {
		t.Fatalf("LineTable(0): got %v, want ErrNullObject", err)
	}

	if _, err := c.VariableTable(0, 1); !errors.Is(err, ErrNullObject) {
		t.Fatalf("VariableTable(0): got %v, want ErrNullObject", err)
	}
}
