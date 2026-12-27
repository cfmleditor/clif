package route

import (
	"fmt"
	"strings"
)

// Problems is what a routes block gets wrong and would otherwise be silent
// about: a rule with nothing to resolve, and a template naming its segments in
// a way that is not understood, which matches no route.
func (c *Config) Problems() []string {
	var out []string

	template := func(at, tmpl string) {
		if err := checkTemplate(tmpl); err != nil {
			out = append(out, fmt.Sprintf("%q is %q, which resolves nothing: %v", at, tmpl, err))
		}
	}

	for i, r := range c.Controllers {
		at := fmt.Sprintf("routes.controllers[%d]", i)

		if r.Component == "" || r.Method == "" {
			out = append(out, fmt.Sprintf("%q needs a \"component\" and a \"method\", so it does nothing", at))

			continue
		}

		template(at+".component", r.Component)
		template(at+".method", r.Method)
	}

	for i, r := range c.Views {
		at := fmt.Sprintf("routes.views[%d]", i)

		if r.Path == "" && !r.LongestDir {
			out = append(out, fmt.Sprintf("%q has no \"path\", so it does nothing", at))

			continue
		}

		template(at+".path", r.Path)
	}

	return out
}

// checkTemplate is why a template's `${...}` cannot be filled in, or nil.
func checkTemplate(tmpl string) error {
	for i := range len(tmpl) {
		if !strings.HasPrefix(tmpl[i:], "${") {
			continue
		}

		m := tmplRefAt(tmpl[i:])
		if m == nil {
			ref, _, _ := strings.Cut(tmpl[i:], "}")

			return fmt.Errorf("%s} is not a segment, written ${1}, ${2+} or ${1:lower}", ref)
		}

		ref := tmpl[i:]
		if _, err := parseRef(ref[m[2]:m[3]], group(ref, m, 4), group(ref, m, 6)); err != nil {
			return err
		}
	}

	return nil
}
