package cfdebug

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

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
	hits   int                    // every time the code ran
	passed int                    // the times the condition held
	hit    *hitCondition
	hitSrc string
	logMsg string
	// fn and comp make it a function breakpoint: the function's name, and the
	// template path its component must end with (empty for any component).
	fn   string
	comp string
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
	ActualLine   int
	Hits         int
	HitCondition string
	// LogMessage is set on a logpoint.
	LogMessage string
	// Function is set on a function breakpoint: what was asked for, such as
	// "User.getName". File and Line are where it resolved.
	Function string
}

// fnSrc is the name a function breakpoint was set with.
func (b *breakpoint) fnSrc() string {
	if b.fn == "" {
		return ""
	}

	if b.comp != "" {
		return b.comp + ":" + b.fn
	}

	return b.fn
}

func (b *breakpoint) info() BreakpointInfo {
	bi := BreakpointInfo{
		ID: b.id, File: b.file, Line: b.line, ActualLine: b.line, Hits: b.hits,
		HitCondition: b.hitSrc, LogMessage: b.logMsg, Function: b.fnSrc(),
	}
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
	return s.SetBreakpointWith(file, line, BreakpointOptions{Condition: cond})
}

// SetBreakpointWith is SetBreakpoint with a hit condition, a log message, or
// both (see BreakpointOptions).
func (s *Session) SetBreakpointWith(file string, line int, o BreakpointOptions) (BreakpointInfo, error) {
	if file == "" || line < 1 {
		return BreakpointInfo{}, errors.New("a breakpoint needs a template and a line number")
	}

	var c *Condition

	if o.Condition != "" {
		var err error

		if c, err = ParseCondition(o.Condition); err != nil {
			return BreakpointInfo{}, err
		}
	}

	hc, err := parseHitCondition(o.HitCondition)
	if err != nil {
		return BreakpointInfo{}, err
	}

	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	s.nextBP++
	bp := &breakpoint{
		id: s.nextBP, file: file, line: line, cond: c,
		hit: hc, hitSrc: strings.TrimSpace(o.HitCondition), logMsg: o.LogMessage,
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
		switch {
		case bp.fn != "":
			if s.fnMatches(bp, ci) {
				s.resolveFn(bp, ci)
			}
		case SourceMatches(src, bp.file):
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

// hitCondition decides, from how many times a breakpoint's condition has
// held, whether this is the time to stop.
type hitCondition struct {
	op string // "==", ">=", ">", "<=", "<" or "%"
	n  int
}

// parseHitCondition reads what an editor's hit count box takes: a number
// (stop on that hit), a comparison with one (`>= 5`), or `% 3` for every
// third. Empty means no hit condition.
func parseHitCondition(text string) (*hitCondition, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}

	typed := text
	op := "=="

	for _, c := range []string{"==", ">=", "<=", ">", "<", "%", "="} {
		if rest, ok := strings.CutPrefix(text, c); ok {
			op, text = c, strings.TrimSpace(rest)

			break
		}
	}

	if op == "=" {
		op = "=="
	}

	n, err := strconv.Atoi(text)
	if err != nil || n < 1 || n > 1e9 {
		return nil, fmt.Errorf("hit condition %q: expected a count such as 5, >= 5 or %% 3", typed)
	}

	return &hitCondition{op: op, n: n}, nil
}

// matches reports whether the count-th time the condition held is a stop.
func (h *hitCondition) matches(count int) bool {
	switch h.op {
	case ">=":
		return count >= h.n
	case ">":
		return count > h.n
	case "<=":
		return count <= h.n
	case "<":
		return count < h.n
	case "%":
		return count%h.n == 0
	}

	return count == h.n
}

// passHit counts a time the breakpoint's condition held, and reports whether
// its hit condition says to stop here.
func (s *Session) passHit(bp *breakpoint) (stop bool, logMsg string) {
	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	bp.passed++

	return bp.hit == nil || bp.hit.matches(bp.passed), bp.logMsg
}

// ---- function breakpoints ---------------------------------------------------

// parseFunctionName reads what names a function: `getName`, `User.getName`,
// `models.User.getName` or `models/User.cfc:getName`. It returns the
// component's template path (empty when none was given) and the function.
func parseFunctionName(name string) (comp, fn string, err error) {
	name = strings.TrimSpace(name)

	switch i := strings.LastIndex(name, ":"); {
	case i >= 0:
		comp, fn = strings.TrimSpace(name[:i]), strings.TrimSpace(name[i+1:])
	case strings.Contains(name, "."):
		j := strings.LastIndex(name, ".")
		comp, fn = strings.TrimSpace(name[:j]), strings.TrimSpace(name[j+1:])
	default:
		fn = name
	}

	if fn == "" || strings.ContainsAny(fn, " \t/\\.:[]()") {
		return "", "", fmt.Errorf("function breakpoint %q: expected getName, User.getName or models/User.cfc:getName", name)
	}

	if comp != "" && !IsCFMLPath(comp) {
		comp = strings.ReplaceAll(comp, ".", "/") + ".cfc"
	}

	return comp, fn, nil
}

// SetFunctionBreakpoint breaks when a component's function is called, at its
// first statement, whichever template calls it. name is the function alone
// (every component's), `User.getName`, a component path and function
// (`models.User.getName`), or a template and function (`models/User.cfc:getName`).
// Like a line breakpoint it stays pending until the component is compiled.
func (s *Session) SetFunctionBreakpoint(name string, o BreakpointOptions) (BreakpointInfo, error) {
	comp, fn, err := parseFunctionName(name)
	if err != nil {
		return BreakpointInfo{}, err
	}

	var c *Condition

	if o.Condition != "" {
		if c, err = ParseCondition(o.Condition); err != nil {
			return BreakpointInfo{}, err
		}
	}

	hc, err := parseHitCondition(o.HitCondition)
	if err != nil {
		return BreakpointInfo{}, err
	}

	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	s.nextBP++
	bp := &breakpoint{
		id: s.nextBP, fn: fn, comp: comp, cond: c,
		hit: hc, hitSrc: strings.TrimSpace(o.HitCondition), logMsg: o.LogMessage,
		locs: map[jdwp.Location]int32{}, srcs: map[string]bool{},
	}
	s.bps = append(s.bps, bp)

	for _, ci := range s.cfClasses {
		if s.fnMatches(bp, ci) {
			s.resolveFn(bp, ci)
		}
	}

	return bp.info(), nil
}

// fnMatches reports whether a compiled class is the function a breakpoint
// names. ColdFusion names a function's class for its component and, after
// $func, the function: cfUser2ecfc242478162$funcGETNAME.
func (s *Session) fnMatches(bp *breakpoint, ci *classInfo) bool {
	_, name, ok := strings.Cut(className(s.classSig(ci)), "$func")
	if !ok || !strings.EqualFold(strings.TrimPrefix(name, "_"), bp.fn) {
		return false
	}

	return bp.comp == "" || SourceMatches(ci.source, bp.comp)
}

// functionEntry is where a function's first statement is: the second line of
// runFunction, the first being the declaration that binds the arguments.
func (s *Session) functionEntry(ci *classInfo) (jdwp.Location, int, bool) {
	for _, m := range s.methods(ci) {
		if m.Name != "runFunction" {
			continue
		}

		var lines []int

		first := map[int]uint64{}

		for _, e := range s.lines(ci, m) {
			l := toCFLine(ci, e.Line)

			idx, known := first[l]
			if !known {
				lines = append(lines, l)
			}

			if !known || e.Index < idx {
				first[l] = e.Index
			}
		}

		if len(lines) == 0 {
			return jdwp.Location{}, 0, false
		}

		sort.Ints(lines)

		line := lines[0]
		if len(lines) > 1 {
			line = lines[1]
		}

		return jdwp.Location{TypeTag: jdwp.TypeTagClass, Class: ci.id, Method: m.ID, Index: first[line]}, line, true
	}

	return jdwp.Location{}, 0, false
}

// resolveFn sets the JDWP breakpoint for a function breakpoint in one class.
// The caller holds bpMu.
func (s *Session) resolveFn(bp *breakpoint, ci *classInfo) {
	loc, line, ok := s.functionEntry(ci)
	if !ok {
		return
	}

	if _, dup := bp.locs[loc]; dup {
		return
	}

	req, err := s.conn.SetEventRequest(jdwp.EventBreakpoint, s.policy(), jdwp.ModLocationOnly{Loc: loc})
	if err != nil {
		return
	}

	bp.locs[loc] = req
	s.reqToBP[req] = bp

	if bp.file == "" {
		bp.file, bp.line = ci.source, line
	}

	if bp.srcs[ci.source] {
		return
	}

	bp.srcs[ci.source] = true

	info := bp.info()
	s.emit(Event{
		Kind: EventBreakpointResolved, Breakpoint: &info,
		Message: fmt.Sprintf("Breakpoint %d (function %s) resolved at %s:%d", bp.id, bp.fnSrc(), ci.source, line),
	})
}
