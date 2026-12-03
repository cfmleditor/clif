package lint

import (
	"strings"
	"testing"
)

// TestFindPageFormsScalesWithUnclosedForms holds findPageForms linear on a
// page whose forms close elsewhere (in an included footer, say). A scan that
// reads to the end of the text for every unclosed <form action="..."> is
// quadratic: an anchored regexp did that for one revision, taking 17s on
// 2,000 such forms where the unanchored pattern took 20ms.
func TestFindPageFormsScalesWithUnclosedForms(t *testing.T) {
	page := func(n int) string {
		return strings.Repeat(`<form action="a.cfm"><input name="x">`+strings.Repeat("y", 40)+"\n", n)
	}

	assertLinearScaling(t, page(500), page(4000), func(s string) { findPageForms(s) })
}
