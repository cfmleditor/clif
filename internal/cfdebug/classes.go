package cfdebug

import (
	"path"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/jdwp"
)

// classInfo caches what the session has learnt about a loaded JVM type.
// Each field is filled once, on first use.
type classInfo struct {
	smap    *smap
	supers  map[string]bool
	sig     string
	source  string
	methods []*methodInfo
	fields  []jdwp.FieldInfo
	ifaces  []jdwp.ReferenceTypeID
	id      jdwp.ReferenceTypeID
	super   jdwp.ReferenceTypeID
	mu      sync.Mutex

	srcLoaded, methodsLoaded, fieldsLoaded, superLoaded, ifacesLoaded bool
}

type methodInfo struct {
	jdwp.MethodInfo

	lines       []jdwp.LineEntry // by bytecode index
	linesLoaded bool
}

var cfExts = []string{".cfm", ".cfc", ".cfml"}

// IsCFMLPath reports whether p names a CFML template or component.
func IsCFMLPath(p string) bool {
	return slices.Contains(cfExts, strings.ToLower(path.Ext(strings.ReplaceAll(p, "\\", "/"))))
}

func (s *Session) class(id jdwp.ReferenceTypeID, sig string) *classInfo {
	s.cmu.Lock()

	ci := s.classes[id]
	if ci == nil {
		ci = &classInfo{id: id, sig: sig}
		s.classes[id] = ci
		s.cmu.Unlock()

		return ci
	}

	s.cmu.Unlock()

	if sig != "" {
		ci.mu.Lock()
		if ci.sig == "" {
			ci.sig = sig
		}
		ci.mu.Unlock()
	}

	return ci
}

func (s *Session) classSig(ci *classInfo) string {
	ci.mu.Lock()
	defer ci.mu.Unlock()

	if ci.sig == "" {
		ci.sig, _ = s.conn.Signature(ci.id)
	}

	return ci.sig
}

// className turns "Lfoo/Bar;" into "foo.Bar" and "[I" into "I[]".
func className(sig string) string {
	switch {
	case strings.HasPrefix(sig, "L") && strings.HasSuffix(sig, ";"):
		return strings.ReplaceAll(sig[1:len(sig)-1], "/", ".")
	case strings.HasPrefix(sig, "["):
		return className(sig[1:]) + "[]"
	}

	return sig
}

// classSource returns the template a class was compiled from, or for a
// Java class its SourceFile. ColdFusion records the template's path in the
// SourceFile attribute; a JSR-45 SMAP is read too, should a build carry one.
func (s *Session) classSource(ci *classInfo) string {
	ci.mu.Lock()
	defer ci.mu.Unlock()

	if ci.srcLoaded {
		return ci.source
	}

	ci.srcLoaded = true

	sf, err := s.conn.SourceFile(ci.id)
	if err == nil && IsCFMLPath(sf) {
		ci.source = sf

		return sf
	}

	if ext, err := s.conn.SourceDebugExtension(ci.id); err == nil && ext != "" {
		if sm := parseSMAP(ext); sm != nil && IsCFMLPath(sm.primary) {
			ci.smap = sm
			ci.source = sm.primary

			return ci.source
		}
	}

	ci.source = sf

	return sf
}

func (s *Session) methods(ci *classInfo) []*methodInfo {
	ci.mu.Lock()
	defer ci.mu.Unlock()

	if !ci.methodsLoaded {
		ms, err := s.conn.Methods(ci.id)
		if err == nil {
			ci.methodsLoaded = true

			for i := range ms {
				ci.methods = append(ci.methods, &methodInfo{MethodInfo: ms[i]})
			}
		}
	}

	return ci.methods
}

func (s *Session) method(ci *classInfo, id jdwp.MethodID) *methodInfo {
	for _, m := range s.methods(ci) {
		if m.ID == id {
			return m
		}
	}

	return nil
}

func (s *Session) lines(ci *classInfo, m *methodInfo) []jdwp.LineEntry {
	ci.mu.Lock()
	defer ci.mu.Unlock()

	if !m.linesLoaded {
		m.linesLoaded = true

		if lt, err := s.conn.LineTable(ci.id, m.ID); err == nil {
			slices.SortFunc(lt, func(a, b jdwp.LineEntry) int {
				switch {
				case a.Index < b.Index:
					return -1
				case a.Index > b.Index:
					return 1
				}

				return 0
			})

			m.lines = lt
		}
	}

	return m.lines
}

func (s *Session) fields(ci *classInfo) []jdwp.FieldInfo {
	ci.mu.Lock()
	defer ci.mu.Unlock()

	if !ci.fieldsLoaded {
		if fs, err := s.conn.Fields(ci.id); err == nil {
			ci.fieldsLoaded = true
			ci.fields = fs
		}
	}

	return ci.fields
}

func (s *Session) superclass(ci *classInfo) jdwp.ReferenceTypeID {
	ci.mu.Lock()
	defer ci.mu.Unlock()

	if !ci.superLoaded {
		ci.superLoaded = true
		ci.super, _ = s.conn.Superclass(ci.id)
	}

	return ci.super
}

func (s *Session) interfaces(ci *classInfo) []jdwp.ReferenceTypeID {
	ci.mu.Lock()
	defer ci.mu.Unlock()

	if !ci.ifacesLoaded {
		ci.ifacesLoaded = true
		ci.ifaces, _ = s.conn.Interfaces(ci.id)
	}

	return ci.ifaces
}

// supertypes returns the signatures of a type and all its supertypes.
func (s *Session) supertypes(ci *classInfo) map[string]bool {
	ci.mu.Lock()
	done := ci.supers
	ci.mu.Unlock()

	if done != nil {
		return done
	}

	out := map[string]bool{}
	seen := map[jdwp.ReferenceTypeID]bool{}
	queue := []jdwp.ReferenceTypeID{ci.id}

	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]

		if id == 0 || seen[id] {
			continue
		}

		seen[id] = true
		c := s.class(id, "")
		out[s.classSig(c)] = true
		queue = append(queue, s.superclass(c))
		queue = append(queue, s.interfaces(c)...)
	}

	ci.mu.Lock()
	ci.supers = out
	ci.mu.Unlock()

	return out
}

// hierarchy returns a class followed by its superclasses.
func (s *Session) hierarchy(ci *classInfo) []*classInfo {
	out := []*classInfo{ci}

	for c := ci; len(out) < 64; {
		sup := s.superclass(c)
		if sup == 0 {
			break
		}

		c = s.class(sup, "")
		out = append(out, c)
	}

	return out
}

// findField finds a field by name through the class hierarchy, exactly
// first and then ignoring case.
func (s *Session) findField(ci *classInfo, name string) *jdwp.FieldInfo {
	for _, fold := range []bool{false, true} {
		for _, c := range s.hierarchy(ci) {
			fs := s.fields(c)
			for i := range fs {
				if fs[i].Name == name || (fold && strings.EqualFold(fs[i].Name, name)) {
					return &fs[i]
				}
			}
		}
	}

	return nil
}

// findMethod finds a concrete method by name and signature prefix in a class,
// its superclasses or its interfaces (for default methods), returning the
// type that declares it.
func (s *Session) findMethod(ci *classInfo, name, sigPrefix string) (*classInfo, *methodInfo) {
	seen := map[jdwp.ReferenceTypeID]bool{}
	queue := s.hierarchy(ci)

	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]

		if seen[c.id] {
			continue
		}

		seen[c.id] = true

		for _, m := range s.methods(c) {
			if m.Name == name && strings.HasPrefix(m.Signature, sigPrefix) && m.Mod&jdwp.ModAbstract == 0 {
				return c, m
			}
		}

		for _, i := range s.interfaces(c) {
			queue = append(queue, s.class(i, ""))
		}
	}

	return nil, nil
}

// ---- lines ----------------------------------------------------------------

func toCFLine(ci *classInfo, javaLine int32) int {
	if ci.smap != nil {
		if l := ci.smap.inputLine(int(javaLine)); l > 0 {
			return l
		}
	}

	return int(javaLine)
}

// lineAt returns the source line of a location, or 0.
func (s *Session) lineAt(ci *classInfo, loc jdwp.Location) int {
	m := s.method(ci, loc.Method)
	if m == nil {
		return 0
	}

	s.classSource(ci) // loads the SMAP, if any

	lines := s.lines(ci, m)

	// lines is sorted by Index; binary search for the last entry <= loc.Index.
	idx := sort.Search(len(lines), func(i int) bool {
		return lines[i].Index > loc.Index
	})
	if idx == 0 {
		return 0
	}

	return toCFLine(ci, lines[idx-1].Line)
}

// findLocations returns the locations to break at for a source line in one
// class, and the line actually used: a line with no code of its own, inside a
// method, moves to the next line that has some.
func (s *Session) findLocations(ci *classInfo, line int) ([]jdwp.Location, int) {
	if locs := s.exactLocations(ci, line); len(locs) > 0 {
		return locs, line
	}

	best := 0

	for _, m := range s.methods(ci) {
		lo, hi, next := 0, 0, 0

		for _, e := range s.lines(ci, m) {
			l := toCFLine(ci, e.Line)
			if lo == 0 || l < lo {
				lo = l
			}

			hi = max(hi, l)

			if l >= line && (next == 0 || l < next) {
				next = l
			}
		}

		if line >= lo && line <= hi && next != 0 && (best == 0 || next < best) {
			best = next
		}
	}

	if best == 0 {
		return nil, 0
	}

	return s.exactLocations(ci, best), best
}

func (s *Session) exactLocations(ci *classInfo, line int) []jdwp.Location {
	var out []jdwp.Location

	for _, m := range s.methods(ci) {
		found := false

		var idx uint64

		for _, e := range s.lines(ci, m) {
			if toCFLine(ci, e.Line) == line && (!found || e.Index < idx) {
				found, idx = true, e.Index
			}
		}

		if found {
			out = append(out, jdwp.Location{TypeTag: jdwp.TypeTagClass, Class: ci.id, Method: m.ID, Index: idx})
		}
	}

	return out
}

// location describes a JVM location.
func (s *Session) location(loc jdwp.Location) Location {
	ci := s.class(loc.Class, "")
	out := Location{Class: className(s.classSig(ci)), Source: s.classSource(ci)}

	if m := s.method(ci, loc.Method); m != nil {
		out.Method = m.Name
	}

	out.Line = s.lineAt(ci, loc)
	out.CFML = IsCFMLPath(out.Source)

	return out
}

// ---- paths ----------------------------------------------------------------

func normPath(p string) string {
	p = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"))
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}

	return strings.TrimPrefix(p, "./")
}

// SourceMatches reports whether a template path the server compiled matches
// one a user gave. The comparison ignores case and the slash direction and
// matches on whole trailing path segments, so "index.cfm", "admin/index.cfm"
// and the full path all name /srv/www/admin/index.cfm.
func SourceMatches(classSrc, want string) bool {
	a, b := normPath(classSrc), normPath(want)
	if a == "" || b == "" {
		return false
	}

	return a == b || strings.HasSuffix(a, "/"+b) || strings.HasSuffix(b, "/"+a)
}
