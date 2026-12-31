package route

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// Use is a place in a file that leads to an action: a route, or a call of a
// route file that draws one.
type Use struct {
	Text       string // as written: the route, or the call's name
	Component  string // the controller's dot-path
	Start, End int
}

// UsesOf is the places in file, whose text is given, that lead to a controller's
// action called name, whichever the controller, in their order.
func (r *Resolver) UsesOf(file, text, name string) []Use {
	var out []Use

	add := func(targets []Target, start, end int) {
		for i := range targets {
			if t := &targets[i]; t.Kind == KindController && strings.EqualFold(t.Method, name) {
				out = append(out, Use{Text: text[start:end], Component: t.Component, Start: start, End: end})

				return
			}
		}
	}

	refs := Scan(text, &r.Config)
	for i := range refs {
		ref := &refs[i]
		// The controller of a call that names the action beside it is one use
		// with it.
		if _, spelled := ref.ActionStart(name); !spelled && !ref.NamedRoute && BesideAction(refs, i, name) {
			continue
		}

		if r.Follows(file, ref) {
			add(r.ResolveFrom(file, ref), int(ref.Start), int(ref.End))
		}
	}

	drawn, targets := r.DrawnRoutes(file), r.Drawn
	if strings.EqualFold(filepath.Base(file), "Router.cfc") {
		drawn = ScanDeclarativeRoutes(file, text)
		targets = func(file string, dr *DeclarativeRoute) []Target {
			return r.ResolveFrom(file, &Ref{Value: dr.Handler + "." + dr.Action, Name: "to"})
		}
	}

	written := len(out)

	for i := range drawn {
		dr := &drawn[i]
		if dr.Handler == "" || dr.End <= dr.Start || dr.End > len(text) || !strings.EqualFold(dr.Action, name) ||
			slices.ContainsFunc(out[:written], func(u Use) bool { return u.Start >= dr.Start && u.Start < dr.End }) {
			continue
		}

		start := dr.Start
		if text[start] == '.' {
			start++
		}

		end := start
		for end < dr.End && lex.IsIdent(text[end]) {
			end++
		}

		add(targets(file, dr), start, end)
	}

	slices.SortStableFunc(out, func(a, b Use) int { return a.Start - b.Start })

	return slices.CompactFunc(out, func(a, b Use) bool { return a.Start == b.Start })
}

// besideAction reports whether other names the action of the call ref names
// the controller of.
func besideAction(other, ref *Ref, name string) bool {
	_, spelled := other.ActionStart(name)

	return ref.Route != "" && other.Route == ref.Route && spelled
}

// BesideAction reports whether refs[i] names the controller of a call that
// names its action, name, beside it.
func BesideAction(refs []Ref, i int, name string) bool {
	return i > 0 && besideAction(&refs[i-1], &refs[i], name) || i+1 < len(refs) && besideAction(&refs[i+1], &refs[i], name)
}
