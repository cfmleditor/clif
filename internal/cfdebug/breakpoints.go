package cfdebug

import (
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/cfmleditor/clif/internal/jdwp"
)

type breakpoint struct {
	cond   *Condition
	locs   map[jdwp.Location]int32 // location -> request id
	srcs   map[string]bool         // templates it resolved in
	file   string
	id     int
	line   int
	actual int
	exact  bool                   // some class has code on the line itself
	moved  map[jdwp.Location]bool // locations set on a later line than asked
	hits   int
}

// BreakpointInfo describes a breakpoint.
type BreakpointInfo struct {
	File      string
	Condition string
	// Sources are the compiled templates it resolved in; empty while the
	// template has not been loaded (the breakpoint is pending).
	Sources []string
	ID      int
	Line    int
	// ActualLine differs from Line when Line had no code and the breakpoint
	// moved to the next line that does.
	ActualLine int
	Hits       int
}

func (b *breakpoint) info() BreakpointInfo {
	bi := BreakpointInfo{ID: b.id, File: b.file, Line: b.line, ActualLine: b.line, Hits: b.hits}
	if b.actual != 0 {
		bi.ActualLine = b.actual
	}

	if b.cond != nil {
		bi.Condition = b.cond.String()
	}

	for src := range b.srcs {
		bi.Sources = append(bi.Sources, src)
	}

	sort.Strings(bi.Sources)

	return bi
}

// SetBreakpoint breaks at a template line. file is matched against the paths
// the server compiled (see SourceMatches), now and as templates load or are
// recompiled later. cond, if not empty, is a condition such as
// `url.id eq 5` (see ParseCondition).
func (s *Session) SetBreakpoint(file string, line int, cond string) (BreakpointInfo, error) {
	if file == "" || line < 1 {
		return BreakpointInfo{}, errors.New("a breakpoint needs a template and a line number")
	}

	var c *Condition

	if cond != "" {
		var err error

		if c, err = ParseCondition(cond); err != nil {
			return BreakpointInfo{}, err
		}
	}

	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	s.nextBP++
	bp := &breakpoint{
		id: s.nextBP, file: file, line: line, cond: c,
		locs: map[jdwp.Location]int32{}, srcs: map[string]bool{},
	}
	s.bps = append(s.bps, bp)

	// Collect matching classes once; apply classes with exact line hits first
	// so classes that would move the breakpoint to a later line are skipped
	// once any class has code on the requested line.
	var fallback []*classInfo

	for _, ci := range s.cfClasses {
		if !SourceMatches(ci.source, file) {
			continue
		}

		if locs := s.exactLocations(ci, line); len(locs) > 0 {
			s.resolveLocs(bp, ci, locs, line)
		} else {
			fallback = append(fallback, ci)
		}
	}

	if !bp.exact {
		for _, ci := range fallback {
			s.resolveIn(bp, ci)
		}
	}

	return bp.info(), nil
}

// Breakpoints lists the breakpoints in the order they were set.
func (s *Session) Breakpoints() []BreakpointInfo {
	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	out := make([]BreakpointInfo, 0, len(s.bps))
	for _, bp := range s.bps {
		out = append(out, bp.info())
	}

	return out
}

// DeleteBreakpoint removes a breakpoint, or every one when id is 0, and
// reports how many went.
func (s *Session) DeleteBreakpoint(id int) int {
	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	n := 0
	s.bps = slices.DeleteFunc(s.bps, func(bp *breakpoint) bool {
		if id != 0 && bp.id != id {
			return false
		}

		for _, req := range bp.locs {
			_ = s.conn.ClearEventRequest(jdwp.EventBreakpoint, req)
			delete(s.reqToBP, req)
		}

		n++

		return true
	})

	return n
}

// registerCFClass records a class compiled from a template and applies the
// breakpoints that name it.
func (s *Session) registerCFClass(id jdwp.ReferenceTypeID) {
	ci := s.class(id, "")

	src := s.classSource(ci)
	if !IsCFMLPath(src) {
		return
	}

	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	if _, ok := s.cfClasses[id]; ok {
		return
	}

	s.cfClasses[id] = ci

	for _, bp := range s.bps {
		if SourceMatches(src, bp.file) {
			s.resolveIn(bp, ci)
		}
	}
}

// resolveIn sets the JDWP breakpoints for bp in one class and reports the
// resolution. The caller holds bpMu.
func (s *Session) resolveIn(bp *breakpoint, ci *classInfo) {
	locs, actual := s.findLocations(ci, bp.line)
	s.resolveLocs(bp, ci, locs, actual)
}

func (s *Session) resolveLocs(bp *breakpoint, ci *classInfo, locs []jdwp.Location, actual int) {
	added, retracted := 0, false

	// A line with code of its own beats one moved to the next line that has some:
	// a component's constructor spans lines whose code is in its functions.
	if actual != bp.line && bp.exact {
		return
	}

	// Code on the line itself turns up after the breakpoint was moved (a
	// cfthread body or a function compiles when first run): take the moved
	// locations back, or the request would stop on a line nobody asked for.
	if actual == bp.line && len(locs) > 0 && len(bp.moved) > 0 {
		for loc := range bp.moved {
			if req, ok := bp.locs[loc]; ok {
				_ = s.conn.ClearEventRequest(jdwp.EventBreakpoint, req)
				delete(s.reqToBP, req)
				delete(bp.locs, loc)
			}
		}

		bp.moved, retracted = nil, true
	}

	for _, loc := range locs {
		if _, ok := bp.locs[loc]; ok {
			continue
		}

		req, err := s.conn.SetEventRequest(jdwp.EventBreakpoint, s.policy(), jdwp.ModLocationOnly{Loc: loc})
		if err != nil {
			continue
		}

		bp.locs[loc] = req
		s.reqToBP[req] = bp
		added++

		if actual != bp.line {
			if bp.moved == nil {
				bp.moved = map[jdwp.Location]bool{}
			}

			bp.moved[loc] = true
		}
	}

	if added == 0 {
		return
	}

	if actual != bp.line {
		bp.actual = actual
	} else {
		bp.actual, bp.exact = 0, true
	}

	isNew := !bp.srcs[ci.source] || retracted
	bp.srcs[ci.source] = true

	if isNew {
		info := bp.info()
		s.emit(Event{
			Kind: EventBreakpointResolved, Breakpoint: &info,
			Message: resolvedMessage(&info, ci.source),
		})
	}
}

func resolvedMessage(bi *BreakpointInfo, src string) string {
	if bi.ActualLine != bi.Line {
		return fmt.Sprintf("Breakpoint %d resolved at %s:%d (line %d has no code)", bi.ID, src, bi.ActualLine, bi.Line)
	}

	return fmt.Sprintf("Breakpoint %d resolved at %s:%d", bi.ID, src, bi.Line)
}

// hitBreakpoint counts a hit and returns the breakpoint a request belongs to.
func (s *Session) hitBreakpoint(req int32) *breakpoint {
	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	bp := s.reqToBP[req]
	if bp != nil {
		bp.hits++
	}

	return bp
}

// ClassInfo is a compiled template the server has loaded.
type ClassInfo struct {
	Class  string
	Source string
}

// CompiledClasses lists the loaded templates whose source contains filter
// (case-insensitive; empty for all), sorted by source.
func (s *Session) CompiledClasses(filter string) []ClassInfo {
	s.bpMu.Lock()
	cis := make([]*classInfo, 0, len(s.cfClasses))

	for _, ci := range s.cfClasses {
		cis = append(cis, ci)
	}
	s.bpMu.Unlock()

	var out []ClassInfo

	for _, ci := range cis {
		if filter == "" || containsFold(ci.source, filter) {
			out = append(out, ClassInfo{Class: className(s.classSig(ci)), Source: ci.source})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}

		return out[i].Class < out[j].Class
	})

	return out
}
