package refs

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
)

// matcher decides which calls of one file are references to a function. It
// reads the file as the unresolved report does, so a call the report follows to
// a function is a reference to that function: the search once typed receivers by
// a cheaper parse of its own, and missed a call on what another call returns, a
// bare call to an inherited method, and one on a variable the two typed apart.
type matcher struct {
	resolver *resolve.Resolver
	file     string
	content  string
	names    []string
	// known, when set, stands for names: whether a function of the name,
	// lowercased, is one to look for.
	known func(name string) bool
	// namedOnly leaves out the functions passed on as values.
	namedOnly bool

	pr *parser.ParseResult

	// calls are the calls of names: the parse's, and the other uses, whose
	// places and kinds other holds.
	calls []parser.CallSite
	other map[uint32]useKind

	// named holds the calls of the file typed by the configured resolvers
	// alone, by where they stand. It is parsed when a call first needs it.
	named     map[uint32]*parser.CallSite
	namedRead bool

	// held is the components each variable is given, filled as calls ask.
	held map[heldKey][]string

	// The verdict on the last call, for a run of calls on one component.
	lastComponent, lastMethod, lastSource string
	lastResolved, lastMatch               bool
}

// newMatcher reads file for the uses of names. other is whether its text allows
// uses that are no call (mayUse).
func newMatcher(r *resolve.Resolver, file, content string, names []string, other bool) *matcher {
	spec := resolve.BatchSpec()
	spec.FindCalls = names

	m := &matcher{resolver: r, file: file, content: content, names: names, pr: r.ParseFile(file, content, spec)}
	m.calls = m.pr.Calls

	if other {
		m.addOtherUses()
	}

	return m
}

// match reports whether call is a reference to the function opts searches for
// (ok), and whether it was followed there. One that is not resolved is a
// candidate: a call of that name on something whose type is not known.
func (m *matcher) match(call *parser.CallSite, opts *Options) (resolved, ok bool) {
	// What a concrete receiver component already answers is the same for each
	// call of the method on it. Sentinel markers (`$any`, `$dynamic`, etc.) and
	// chained calls depend on each call site.
	repeats := call.Component != "" && !strings.HasPrefix(call.Component, "$") && len(call.Chain) == 0

	if repeats && call.Component == m.lastComponent && call.FuncName == m.lastMethod && opts.SourceFile == m.lastSource {
		resolved, ok = m.lastResolved, m.lastMatch
	} else {
		var cacheable bool

		resolved, ok, cacheable = m.follow(call, opts)

		m.lastComponent = ""
		if repeats && cacheable {
			m.lastComponent, m.lastMethod, m.lastSource = call.Component, call.FuncName, opts.SourceFile
			m.lastResolved, m.lastMatch = resolved, ok
		}
	}

	// A word passed on is most often data: it counts only when it is followed.
	if m.kind(call) == useAsValue {
		return resolved, ok && resolved
	}

	if !ok && m.mayBe(call, opts) {
		return false, true
	}

	return resolved, ok
}

// kind is how call uses the function it names.
func (m *matcher) kind(call *parser.CallSite) useKind {
	if !call.HasSpan {
		return useCall
	}

	return m.other[call.StartByte]
}

func (m *matcher) follow(call *parser.CallSite, opts *Options) (resolved, ok, cacheable bool) {
	dir := filepath.Dir(m.file)

	if call.Component != "" && !strings.HasPrefix(call.Component, "$") && len(call.Chain) == 0 && opts.componentCalls(call.Component, call.FuncName, dir) {
		return true, true, true
	}

	target, reason := m.resolver.ResolveCallTarget(call, m.pr, dir)

	switch {
	case reason == "" && target.Component != "" && opts.componentCalls(target.Component, call.FuncName, dir):
		return true, true, false
	case reason == "" && target.Kind.Definite():
		return true, opts.SourceFile == "" || target.URI.IsFile() && opts.isSource(fileuri.Path(target.URI)), false
	case target.Kind == resolve.TargetBuiltin:
		return true, false, false // a method of a built-in value, or of a Java object
	case call.Variable == "" && call.Component == "" && len(call.Chain) == 0:
		return false, false, false // a built-in function, or one nothing declares
	case reason == "" && target.Kind == resolve.TargetDynamic && m.resolver.ComponentPath(target.Component, dir) == "":
		// Accepted without knowing what answers it, such as a bean's id that
		// names no file: it may be the function. A configured resolver may say.
	case len(call.Chain) == 0 && m.isOther(call.Component, dir, opts), m.isOther(target.Component, dir, opts):
		return false, false, false
	}

	// Not followed. A configured resolver may still name the component where
	// the function called declares that it returns any.
	if named := m.byResolvers(call); named != nil {
		if opts.componentCalls(named.Component, call.FuncName, dir) {
			return true, true, false
		}

		if m.resolver.ResolveFunc(named.Component, call.FuncName, dir) != nil {
			return true, false, false
		}
	}

	return false, true, false
}

// heldKey is a variable, lowercased, as seen in the function starting at a line.
type heldKey struct {
	variable string
	start    int
}

// holds are the components the variable call is made on is given, in the
// function or as a variable of the component. One given `new A()` in one branch
// and `new B()` in the other holds either where they meet, and the resolver
// answers with the nearest.
func (m *matcher) holds(call *parser.CallSite) []string {
	if call.Variable == "" || len(call.Chain) > 0 {
		return nil
	}

	scope := m.pr.FuncScopeAt(int(call.Line))
	key := heldKey{strings.ToLower(call.Variable), scope.Start}

	if held, read := m.held[key]; read {
		return held
	}

	name, scoped := strings.CutPrefix(key.variable, "variables.")
	if !scoped {
		name, scoped = strings.CutPrefix(key.variable, "this.")
	}

	var held []string

	add := func(refs []parser.ComponentRef) {
		for i := range refs {
			ref := &refs[i]
			if ref.BaseGuess || ref.Component == "" || strings.HasPrefix(ref.Component, "$") || !strings.EqualFold(ref.Variable, name) {
				continue
			}

			for alt := range strings.SplitSeq(ref.Component, "|") {
				if !slices.Contains(held, alt) {
					held = append(held, alt)
				}
			}
		}
	}

	if !scoped && scope.Start >= 0 {
		local, _ := m.pr.FuncRefs(scope.Start, scope.End)
		add(local)
	}

	// A local of the name hides the component's.
	if len(held) == 0 {
		add(m.pr.ComponentRefs)
	}

	if m.held == nil {
		m.held = map[heldKey][]string{}
	}

	m.held[key] = held

	return held
}

// mayBe reports whether a call followed elsewhere is on a variable also given
// what is searched for.
func (m *matcher) mayBe(call *parser.CallSite, opts *Options) bool {
	return opts.SourceFile != "" && slices.ContainsFunc(m.holds(call), func(c string) bool {
		return opts.componentCalls(c, call.FuncName, filepath.Dir(m.file))
	})
}

// shared reports whether a call followed to what is searched for is on a
// variable also given another component that has the method.
func (m *matcher) shared(call *parser.CallSite, opts *Options) bool {
	dir := filepath.Dir(m.file)

	return opts.SourceFile != "" && slices.ContainsFunc(m.holds(call), func(c string) bool {
		return !opts.componentCalls(c, call.FuncName, dir) && m.resolver.ResolveFunc(c, call.FuncName, dir) != nil
	})
}

// byResolvers is call as the configured resolvers alone type it, or nil when
// they do not.
func (m *matcher) byResolvers(call *parser.CallSite) *parser.CallSite {
	if !call.HasSpan || len(call.Chain) > 0 {
		return nil
	}

	if !m.namedRead {
		m.namedRead = true
		m.named = map[uint32]*parser.CallSite{}

		pr := m.resolver.ParseFile(m.file, m.content, resolve.ParseSpec{Calls: true, AllScopes: true, ByResolversOnly: true, FindCalls: m.names})
		for i := range pr.Calls {
			if c := &pr.Calls[i]; c.HasSpan && c.Component != "" && !strings.HasPrefix(c.Component, "$") {
				m.named[c.StartByte] = c
			}
		}
	}

	return m.named[call.StartByte]
}

// isOther reports whether component, on which a call was not followed to a
// method, is known not to be what is searched for. One that has a file but not
// the method is a type read wrongly as often as a mistake in the code, and one
// that names no file may be what is searched for when it ends in a searched file's name: `new
// models.Svc()` where nothing maps models. "$any" and the other markers say only
// that nothing is known.
func (m *matcher) isOther(component, dir string, opts *Options) bool {
	if component == "" || strings.HasPrefix(component, "$") {
		return false
	}

	if opts.SourceFile == "" {
		return true
	}

	if m.resolver.ComponentPath(component, dir) != "" {
		return false
	}

	last := component[strings.LastIndexAny(component, "./")+1:]
	named := func(path string) bool {
		return strings.EqualFold(last, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	}

	return !named(opts.SourceFile) && !slices.ContainsFunc(opts.AlsoSources, named)
}
