package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestRoutesJSONListsAreNeverNull holds `clif routes --format json` to lists
// where nothing is found: a script that reads one would fail on null.
func TestRoutesJSONListsAreNeverNull(t *testing.T) {
	for _, onlyUnresolved := range []bool{false, true} {
		out := filepath.Join(t.TempDir(), "routes.json")
		if err := writeRoutesOutput(out, "json", "", onlyUnresolved, 0, &routeScanResult{}); err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}

		var got map[string]json.RawMessage
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}

		for _, key := range []string{"resolved", "unresolved"} {
			if string(got[key]) != "[]" {
				t.Errorf("only unresolved %v: %s = %s, want []", onlyUnresolved, key, got[key])
			}
		}
	}
}
