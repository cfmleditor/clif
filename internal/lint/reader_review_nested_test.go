package lint

import (
	"testing"
)

// A nested CFML comment ends at its own close, not at the inner one.
func TestReviewFix_NestedCFMLComments(t *testing.T) {
	const open, shut = "<!--- a <!--- b ---> ", " --->"

	secret := open + `<input type="password" value="#form.pw#">` + shut
	if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "a.cfm", secret); len(got) != 0 {
		t.Errorf("commented-out input: %q", got)
	}

	for _, script := range []string{
		"<script>\n" + open + "window.open(url, '_blank');" + shut + "\n</script>",
		"<script>\n" + open + "window.open(url);" + shut + "\n</script>",
	} {
		if got := runSecurityRule(t, "WINDOW_OPEN_NO_NOOPENER", "a.cfm", script); len(got) != 0 {
			t.Errorf("commented-out window.open: %q", got)
		}
	}
}
