package cfdebug

import (
	"strings"
	"testing"
)

func TestQueryCurrentRowStructKeyCanBeSetAndChildrenBounded(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 17, "")
	h.waitStop()

	// Limit parameter on query Children must bound the returned row count.
	v, err := h.s.Evaluate(0, 0, "request.q")
	if err != nil {
		t.Fatalf("Evaluate(request.q): %v", err)
	}

	rows, err := h.s.Children(0, v.Ref, 2)
	if err != nil {
		t.Fatalf("Children(limit=2): %v", err)
	}

	if len(rows) != 2 {
		t.Fatalf("Children(limit=2) returned %d rows, want 2", len(rows))
	}

	if !strings.HasPrefix(rows[0].Value, `{id=7, name="Ada"`) || !strings.HasPrefix(rows[1].Value, `{id=8, name="Bob"`) {
		t.Errorf("unexpected bounded rows: %+v", rows)
	}

	// Setting a query cell directly (indexed row) is still rejected.
	if err := h.s.SetValue(0, 0, "request.q.tags[1]", "1"); err == nil || !strings.Contains(err.Error(), "not set") {
		t.Fatalf("expected query cell write rejection, got %v", err)
	}

	// Setting a key inside a struct held in the current row (non-row-index member)
	// must NOT be rejected by the query-cell guard.
	// On row 3 of request.q, tags is a struct `{k="v"}`; on row 1 it is an array,
	// so evaluating `request.q.tags.k` reaches assign() instead of failing the
	// query-cell guard ("not set or watched").
	if err := h.s.SetValue(0, 0, "request.q.tags.k", `"updated"`); err != nil && strings.Contains(err.Error(), "a query's cells") {
		t.Fatalf("non-indexed struct key under query current row was wrongly rejected by query-cell guard: %v", err)
	}
}
