package config

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/testutil"
)

// Every key a .clif.json can hold is in the README, written as code, so a key
// cannot ship that only the source describes.
func TestReadmeNamesEveryConfigKey(t *testing.T) {
	readme, err := os.ReadFile(testutil.Testdata("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}

	seen := map[reflect.Type]bool{}
	checked := 0

	var walk func(typ reflect.Type, at string)

	walk = func(typ reflect.Type, at string) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map:
			walk(typ.Elem(), at)

			return
		case reflect.Struct:
		default:
			return
		}

		if seen[typ] {
			return
		}

		seen[typ] = true

		for field := range typ.Fields() {
			key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if key == "" || key == "-" {
				continue
			}

			checked++

			// `key` in prose, "key" in an example, or `block.key`.
			if !regexp.MustCompile("[`\".]" + regexp.QuoteMeta(key) + "[`\"]").Match(readme) {
				t.Errorf("README.md does not mention %s%s", at, key)
			}

			walk(field.Type, at+key+".")
		}
	}

	walk(reflect.TypeFor[JSON](), "")

	if checked < 60 {
		t.Errorf("checked %d keys; the walk is missing some", checked)
	}
}
