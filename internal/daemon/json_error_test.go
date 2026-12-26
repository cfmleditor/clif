package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAConfigErrorNamesWhatJSONDoesNotTake(t *testing.T) {
	for src, want := range map[string]string{
		"{\"a\": 1, // why\n\"b\": 2}":  "line 1, column 10: ",
		"{\n/* why */ \"a\": 1}":        "(JSON takes no comments)",
		"{\"a\": 1,\n}":                 "(JSON takes no comma after the last value)",
		`{"a": ["b", ]}`:                "(JSON takes no comma after the last value)",
		`{"a": 1`:                       "unexpected end",
		`{"a" 1}`:                       "after object key",
		"{\"a\": 1, // why\n\"b\": 2} ": "(JSON takes no comments)",
	} {
		var v map[string]any

		got := jsonErrorAt([]byte(src), json.Unmarshal([]byte(src), &v)).Error()
		if !strings.Contains(got, want) || !strings.Contains(want, "(JSON") && !strings.Contains(src, "//") && strings.Contains(got, "(JSON") {
			t.Errorf("%q: %s; want %s", src, got, want)
		}
	}
}
