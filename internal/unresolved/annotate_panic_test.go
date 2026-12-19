package unresolved

import (
	"slices"
	"sync"
	"testing"
)

// A panic annotating one file leaves the rest annotated, rather than ending
// the process.
func TestAPanicOnOneFileDoesNotEndTheOthers(t *testing.T) {
	var (
		mu   sync.Mutex
		done []string
	)

	parallel([]string{"a", "b", "c", "d"}, func(file string) {
		if file == "b" {
			panic("boom")
		}

		mu.Lock()
		defer mu.Unlock()

		done = append(done, file)
	})

	slices.Sort(done)

	if want := []string{"a", "c", "d"}; !slices.Equal(done, want) {
		t.Errorf("annotated %v, want %v", done, want)
	}
}
