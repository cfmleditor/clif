package docs

import "testing"

func TestRound5_AllMemberFunctionsDeterministic(t *testing.T) {
	t.Parallel()

	first := AllMemberFunctions()
	if len(first) == 0 {
		t.Fatal("expected non-empty member functions")
	}

	for range 20 {
		got := AllMemberFunctions()
		if len(got) != len(first) {
			t.Fatalf("len mismatch: %d vs %d", len(got), len(first))
		}

		for i := range first {
			if got[i].Name != first[i].Name || got[i].Entry.Name != first[i].Entry.Name {
				t.Fatalf("non-deterministic order at %d: %s/%s vs %s/%s",
					i, got[i].Name, got[i].Entry.Name, first[i].Name, first[i].Entry.Name)
			}
		}
	}
}
