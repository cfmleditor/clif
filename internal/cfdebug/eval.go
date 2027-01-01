package cfdebug

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/jdwp"
)

// Scopes are the CF scopes Scope and expressions know by name.
var Scopes = []string{
	"VARIABLES", "LOCAL", "ARGUMENTS", "THIS", "URL", "FORM", "CGI", "COOKIE",
	"REQUEST", "SESSION", "APPLICATION", "SERVER", "CLIENT", "ATTRIBUTES", "CALLER", "THISTAG", "THREAD",
}

// unscopedOrder is where CFML looks for an unscoped variable.
var unscopedOrder = []string{"LOCAL", "ARGUMENTS", "VARIABLES", "CGI", "URL", "FORM", "COOKIE", "CLIENT"}

// IsScope reports whether name is a CF scope's name.
func IsScope(name string) bool { return slices.Contains(Scopes, strings.ToUpper(name)) }

// segment is one step of a path: .name, [n] or ["key"].
type segment struct {
	name    string
	index   int
	isIndex bool
	quoted  bool
}

// parsePath splits an expression such as `url.id`, `variables.user["name"]`
// or `local.items[2].title` into segments.
func parsePath(expr string) ([]segment, error) {
	expr = strings.TrimSpace(expr)

	var segs []segment

	for i := 0; i < len(expr); {
		switch c := expr[i]; {
		case c == '.':
			i++
		case c == '[':
			seg, next, err := parseBracket(expr, i)
			if err != nil {
				return nil, err
			}

			segs, i = append(segs, seg), next
		case isIdentByte(c) || c == '$':
			j := i + 1
			for j < len(expr) && isIdentByte(expr[j]) {
				j++
			}

			segs, i = append(segs, segment{name: expr[i:j]}), j
		default:
			return nil, fmt.Errorf("unexpected %q in %q", c, expr)
		}
	}

	if len(segs) == 0 || segs[0].isIndex || segs[0].quoted {
		return nil, fmt.Errorf("%q does not start with a variable name", expr)
	}

	return segs, nil
}

func isIdentByte(c byte) bool {
	return c == '_' || c > 127 || unicode.IsLetter(rune(c)) || unicode.IsDigit(rune(c))
}

func parseBracket(expr string, i int) (segment, int, error) {
	j := i + 1
	for j < len(expr) && (expr[j] == ' ' || expr[j] == '\t') {
		j++
	}

	if j < len(expr) && (expr[j] == '"' || expr[j] == '\'') {
		q := expr[j]
		k := j + 1

		// As in any CFML string, a doubled quote is one and a backslash is itself.
		for k < len(expr) && (expr[k] != q || k+1 < len(expr) && expr[k+1] == q) {
			if expr[k] == q {
				k++
			}

			k++
		}

		if k >= len(expr) {
			return segment{}, 0, fmt.Errorf("unclosed quote in %q", expr)
		}

		name := unquoteCFML(expr[j : k+1])

		end := k + 1
		for end < len(expr) && (expr[end] == ' ' || expr[end] == '\t') {
			end++
		}

		if end >= len(expr) || expr[end] != ']' {
			return segment{}, 0, fmt.Errorf("unclosed [ in %q", expr)
		}

		return segment{name: name, quoted: true}, end + 1, nil
	}

	end := strings.IndexByte(expr[i:], ']')
	if end < 0 {
		return segment{}, 0, fmt.Errorf("unclosed [ in %q", expr)
	}

	inner := strings.TrimSpace(expr[i+1 : i+end])
	next := i + end + 1

	n, err := strconv.Atoi(inner)
	if err != nil {
		return segment{}, 0, fmt.Errorf("[%s]: an index is a number, a key is quoted", inner)
	}

	return segment{index: n, isIndex: true}, next, nil
}

// frameAt returns the JDWP frames of a held thread and checks idx.
func (s *Session) frameAt(th jdwp.ThreadID, idx int) ([]jdwp.Frame, error) {
	frames, err := s.conn.Frames(th, 0, -1)
	if err != nil {
		return nil, err
	}

	if idx < 0 || idx >= len(frames) {
		return nil, fmt.Errorf("no frame %d (the stack has %d)", idx, len(frames))
	}

	return frames, nil
}

// Evaluate reads an expression in a stopped thread's frame: a scope
// (`variables`), a dotted or bracketed path into one (`url.id`,
// `local.items[1].title`, `form["first-name"]`), or an unscoped name, looked
// up as CFML would. `$this` is the frame's Java this, `$pc` the page context
// and `$<name>` a JVM local or argument (see Locals).
func (s *Session) Evaluate(t ThreadID, frame int, expr string) (Variable, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(t)
	if err != nil {
		return Variable{}, err
	}

	e, err := parseExpr(expr)
	if err != nil {
		return Variable{}, err
	}

	ev := s.evaluator(st.thread, frame)
	name := strings.TrimSpace(expr)

	// A path keeps its JVM value, so a struct or array stays expandable.
	if e.kind == exPath {
		v, err := ev.path(e)
		if err != nil {
			return Variable{}, err
		}

		return s.describe(st.thread, name, v), nil
	}

	v, err := ev.eval(e)
	if err != nil {
		return Variable{}, err
	}

	return ev.variable(name, v), nil
}

func (s *Session) evalPath(th jdwp.ThreadID, frame int, expr string) (jdwp.Value, error) {
	segs, err := parsePath(expr)
	if err != nil {
		return jdwp.Value{}, err
	}

	return s.evalSegs(th, frame, segs)
}

func (s *Session) evalSegs(th jdwp.ThreadID, frame int, segs []segment) (jdwp.Value, error) {
	v, rest, err := s.evalRoot(th, frame, segs)
	if err != nil {
		return jdwp.Value{}, err
	}

	for len(rest) > 0 {
		used := 1

		if s.holdsQuery(v) {
			v, used, err = s.queryMember(th, v, rest)
		} else {
			v, err = s.member(th, v, rest[0])
		}

		if err != nil {
			return jdwp.Value{}, err
		}

		rest = rest[used:]
	}

	return v, nil
}

// evalRoot resolves the first segment (or, unscoped, the first two) and
// returns the segments still to apply.
func (s *Session) evalRoot(th jdwp.ThreadID, frame int, segs []segment) (jdwp.Value, []segment, error) {
	first := segs[0].name

	switch {
	case strings.HasPrefix(first, "$"):
		v, err := s.jvmRoot(th, frame, first[1:])

		return v, segs[1:], err
	case IsScope(first):
		v, err := s.scope(th, frame, first)

		return v, segs[1:], err
	}

	for _, sc := range unscopedOrder {
		scope, err := s.scope(th, frame, sc)
		if err != nil || scope.IsNull() {
			continue
		}

		if v, found, err := s.lookupKey(th, scope, first); err == nil && found {
			return v, segs[1:], nil
		}
	}

	return jdwp.Value{}, nil, &undefinedError{name: first}
}

func (s *Session) jvmRoot(th jdwp.ThreadID, frame int, name string) (jdwp.Value, error) {
	switch strings.ToLower(name) {
	case "this":
		frames, err := s.frameAt(th, frame)
		if err != nil {
			return jdwp.Value{}, err
		}

		return s.conn.ThisObject(th, frames[frame].ID)
	case "pc":
		pc, err := s.pageContext(th, frame)

		return jdwp.ObjectValue(jdwp.TagObject, pc), err
	}

	locals, err := s.locals(th, frame)
	if err != nil {
		return jdwp.Value{}, err
	}

	for i := range locals {
		if locals[i].Name == name {
			return locals[i].val, nil
		}
	}

	return jdwp.Value{}, fmt.Errorf("no JVM local %s in this frame", name)
}

// member applies one segment to a value.
func (s *Session) member(th jdwp.ThreadID, v jdwp.Value, seg segment) (jdwp.Value, error) {
	if v.IsNull() || !v.IsObject() || v.Tag == jdwp.TagString {
		return jdwp.Value{}, fmt.Errorf("cannot look up %s in a simple value", segLabel(seg))
	}

	rt, err := s.conn.ObjectType(v.Obj)
	if err != nil {
		return jdwp.Value{}, err
	}

	ci := s.class(rt, "")
	sig := s.classSig(ci)

	switch {
	case strings.HasPrefix(sig, "["):
		return s.indexArray(v.Obj, seg)
	case s.kindOf(ci) == kindMap:
		if seg.isIndex {
			seg.name = strconv.Itoa(seg.index)
		}

		val, found, err := s.lookupKey(th, v, seg.name)
		if err == nil && !found {
			err = &missingError{fmt.Sprintf("key %s does not exist", seg.name)}
		}

		return val, err
	case s.kindOf(ci) == kindList:
		if !seg.isIndex {
			return jdwp.Value{}, fmt.Errorf("an array takes an index, not .%s", seg.name)
		}

		if seg.index < 1 || seg.index > s.size(th, v.Obj) {
			return jdwp.Value{}, &missingError{fmt.Sprintf("index %d is out of range", seg.index)}
		}

		return s.invoke(th, v.Obj, "get", "(I)", jdwp.IntValue(conv.Int32(seg.index-1)))
	}

	f := s.findField(ci, seg.name)
	if f == nil || seg.isIndex {
		return jdwp.Value{}, fmt.Errorf("%s has no field %s", className(sig), segLabel(seg))
	}

	vals, err := s.conn.ObjectValues(v.Obj, []jdwp.FieldID{f.ID})
	if err != nil {
		return jdwp.Value{}, err
	}

	if len(vals) == 0 {
		return jdwp.Value{}, fmt.Errorf("missing value for field %s", f.Name)
	}

	return vals[0], nil
}

func segLabel(seg segment) string {
	if seg.isIndex {
		return fmt.Sprintf("[%d]", seg.index)
	}

	return seg.name
}

func (s *Session) indexArray(arr jdwp.ObjectID, seg segment) (jdwp.Value, error) {
	n, err := s.conn.ArrayLength(arr)
	if err != nil {
		return jdwp.Value{}, err
	}

	if !seg.isIndex || seg.index < 1 || seg.index > n {
		return jdwp.Value{}, fmt.Errorf("%s is out of range for an array of %d", segLabel(seg), n)
	}

	vals, err := s.conn.ArrayValues(arr, seg.index-1, 1)
	if err != nil {
		return jdwp.Value{}, err
	}

	if len(vals) == 0 {
		return jdwp.Value{}, fmt.Errorf("missing element %s", segLabel(seg))
	}

	return vals[0], nil
}

// lookupKey finds a key in a map ignoring case, as CFML struct keys are.
func (s *Session) lookupKey(th jdwp.ThreadID, m jdwp.Value, key string) (jdwp.Value, bool, error) {
	// Fast path: direct Map.get on exact and upper-case spellings (CFML
	// Structs/Scopes are case-insensitive or upper-cased). Only fall back to
	// scanning entrySet when a direct lookup returns null/miss.
	upper := strings.ToUpper(key)
	candidates := []string{key}

	if upper != key {
		candidates = append(candidates, upper)
	}

	for _, candidate := range candidates {
		ks, err := s.newString(th, candidate)
		if err != nil {
			break
		}

		val, err := s.invoke(th, m.Obj, "get", "(Ljava/lang/Object;)Ljava/lang/Object;", ks)
		if err != nil {
			continue
		}

		if !val.IsNull() {
			return val, true, nil
		}

		if has, err := s.invoke(th, m.Obj, "containsKey", "(Ljava/lang/Object;)Z", ks); err == nil && has.Tag == jdwp.TagBoolean && has.Raw[7] != 0 {
			return val, true, nil
		}
	}

	// ColdFusion's own Scope/Struct maps are case-insensitive on Map.get; if
	// direct lookup missed, scanning entrySet will not find it either.
	if rt, err := s.conn.ObjectType(m.Obj); err == nil {
		if strings.HasPrefix(s.classSig(s.class(rt, "")), "Lcoldfusion/runtime/") {
			return jdwp.Value{}, false, nil
		}
	}

	return s.findEntry(th, m.Obj, key)
}

// Scope reads a CF scope in a stopped thread's frame.
func (s *Session) Scope(t ThreadID, frame int, name string) (Variable, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(t)
	if err != nil {
		return Variable{}, err
	}

	v, err := s.scope(st.thread, frame, name)
	if err != nil {
		return Variable{}, err
	}

	return s.describe(st.thread, strings.ToUpper(name), v), nil
}

// scope finds a CF scope. LOCAL and ARGUMENTS come from the nearest
// function frame's own arguments when it has them; every scope can also be
// asked of the page context, through SymTab_findBuiltinScope, which
// ColdFusion's page context provides.
func (s *Session) scope(th jdwp.ThreadID, frame int, name string) (jdwp.Value, error) {
	name = strings.ToUpper(name)

	if name == "LOCAL" || name == "ARGUMENTS" {
		want := map[string]string{"LOCAL": "LocalScope", "ARGUMENTS": "ArgumentCollection"}[name]
		if v, ok := s.argOfType(th, frame, want); ok {
			return v, nil
		}
	}

	pc, err := s.pageContext(th, frame)
	if err != nil {
		return jdwp.Value{}, err
	}

	switch name {
	case "THIS", "ATTRIBUTES", "CALLER", "THISTAG", "THREAD":
		// A component's own scope, and a custom tag's attributes, caller and
		// thistag, are keys of the VARIABLES scope of the page that has them; a
		// cfthread body gets its attributes and thread scope as arguments.
		for _, holder := range []string{"VARIABLES", "ARGUMENTS"} {
			h, err := s.scope(th, frame, holder)
			if err != nil {
				continue
			}

			if v, found, err := s.lookupKey(th, h, name); err == nil && found && !v.IsNull() {
				return v, nil
			}
		}

		return jdwp.Value{}, fmt.Errorf("the %s scope is not available here", name)
	}

	str, err := s.newString(th, name)
	if err != nil {
		return jdwp.Value{}, err
	}

	v, err := s.invoke(th, pc, "SymTab_findBuiltinScope", "(Ljava/lang/String;)", str)
	if err != nil {
		return jdwp.Value{}, fmt.Errorf("reading %s: %w", name, err)
	}

	if v.IsNull() {
		// findBuiltinScope answers only for the built-in scopes (URL, FORM, CGI, ...).
		// The page's own scopes are fields of the page context.
		if f, ok := map[string]string{"VARIABLES": "SymTab_varScope", "LOCAL": "localScopeContainer"}[name]; ok {
			if fv, ok := s.objectField(pc, f); ok {
				return fv, nil
			}
		}

		return jdwp.Value{}, fmt.Errorf("the %s scope is not available here", name)
	}

	return v, nil
}

// objectField reads a non-null object field of obj by name.
func (s *Session) objectField(obj jdwp.ObjectID, name string) (jdwp.Value, bool) {
	rt, err := s.conn.ObjectType(obj)
	if err != nil {
		return jdwp.Value{}, false
	}

	f := s.findField(s.class(rt, ""), name)
	if f == nil {
		return jdwp.Value{}, false
	}

	vals, err := s.conn.ObjectValues(obj, []jdwp.FieldID{f.ID})
	if err != nil || len(vals) == 0 || vals[0].IsNull() {
		return jdwp.Value{}, false
	}

	return vals[0], true
}

var errNoPageContext = errors.New("no ColdFusion page context on this thread's stack " +
	"(is it stopped in compiled CFML?)")

// pageContext finds the request's page context: a frame's this, a field of
// it named pageContext, or an argument that is or holds one, searching from
// frame outwards.
func (s *Session) pageContext(th jdwp.ThreadID, frame int) (jdwp.ObjectID, error) {
	frames, err := s.frameAt(th, frame)
	if err != nil {
		return 0, err
	}

	for i := frame; i < len(frames); i++ {
		var cands []jdwp.Value

		if this, err := s.conn.ThisObject(th, frames[i].ID); err == nil && !this.IsNull() {
			cands = append(cands, this)
		}

		cands = append(cands, s.frameArgs(th, &frames[i])...)

		for _, c := range cands {
			if c.IsNull() || !c.IsObject() {
				continue
			}

			if pc := s.asPageContext(c.Obj); pc != 0 {
				return pc, nil
			}
		}
	}

	return 0, errNoPageContext
}

// asPageContext returns obj if it is a page context, the page context it
// holds in a pageContext field, or 0.
func (s *Session) asPageContext(obj jdwp.ObjectID) jdwp.ObjectID {
	rt, err := s.conn.ObjectType(obj)
	if err != nil {
		return 0
	}

	ci := s.class(rt, "")
	if _, m := s.findMethod(ci, "SymTab_findBuiltinScope", "(Ljava/lang/String;)"); m != nil {
		return obj
	}

	f := s.findField(ci, "pageContext")
	if f == nil {
		return 0
	}

	vals, err := s.conn.ObjectValues(obj, []jdwp.FieldID{f.ID})
	if err != nil || len(vals) == 0 || vals[0].IsNull() {
		return 0
	}

	if rt2, err := s.conn.ObjectType(vals[0].Obj); err == nil {
		if _, m := s.findMethod(s.class(rt2, ""), "SymTab_findBuiltinScope", "("); m != nil {
			return vals[0].Obj
		}
	}

	return 0
}

// argOfType returns the first argument, in frame or a frame outside it up to
// the nearest page, whose class name contains typeName.
func (s *Session) argOfType(th jdwp.ThreadID, frame int, typeName string) (jdwp.Value, bool) {
	frames, err := s.frameAt(th, frame)
	if err != nil {
		return jdwp.Value{}, false
	}

	for i := frame; i < len(frames); i++ {
		for _, a := range s.frameArgs(th, &frames[i]) {
			if a.IsNull() {
				continue
			}

			if rt, err := s.conn.ObjectType(a.Obj); err == nil && strings.Contains(s.classSig(s.class(rt, "")), typeName) {
				return a, true
			}
		}
	}

	return jdwp.Value{}, false
}

// frameArgs reads a frame's object arguments by slot, which needs no local
// variable table: argument slots follow from the method's signature.
func (s *Session) frameArgs(th jdwp.ThreadID, f *jdwp.Frame) []jdwp.Value {
	ci := s.class(f.Location.Class, "")

	m := s.method(ci, f.Location.Method)
	if m == nil {
		return nil
	}

	var reqs []jdwp.SlotReq

	slot := 1
	if m.Mod&jdwp.ModStatic != 0 {
		slot = 0
	}

	for _, t := range argTypes(m.Signature) {
		if t[0] == 'L' || t[0] == '[' {
			reqs = append(reqs, jdwp.SlotReq{Slot: conv.Int32(slot), Tag: t[0]})
		}

		slot += slotWidth(t)
	}

	if len(reqs) == 0 {
		return nil
	}

	vals, err := s.conn.FrameValues(th, f.ID, reqs)
	if err != nil {
		return nil
	}

	return vals
}

func slotWidth(t string) int {
	if t == "J" || t == "D" {
		return 2
	}

	return 1
}

// argTypes splits a method signature's parameters: "(ILjava/lang/String;[J)V"
// gives "I", "Ljava/lang/String;" and "[J".
func argTypes(sig string) []string {
	open, closeAt := strings.IndexByte(sig, '('), strings.IndexByte(sig, ')')
	if open < 0 || closeAt < open {
		return nil
	}

	params := sig[open+1 : closeAt]

	var out []string

	for i := 0; i < len(params); {
		j := i
		for j < len(params) && params[j] == '[' {
			j++
		}

		if j >= len(params) {
			break
		}

		if params[j] == 'L' {
			if k := strings.IndexByte(params[j:], ';'); k >= 0 {
				j += k
			} else {
				j = len(params) - 1
			}
		}

		out = append(out, params[i:j+1])
		i = j + 1
	}

	return out
}

// Locals lists a frame's JVM locals: from the local variable table when the
// method has one, otherwise its arguments, as arg0, arg1, ... Compiled CFML
// carries no table, so for a template the CF scopes are the way in.
func (s *Session) Locals(t ThreadID, frame int) ([]Variable, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(t)
	if err != nil {
		return nil, err
	}

	return s.locals(st.thread, frame)
}

func (s *Session) locals(th jdwp.ThreadID, frame int) ([]Variable, error) {
	frames, err := s.frameAt(th, frame)
	if err != nil {
		return nil, err
	}

	f := &frames[frame]
	ci := s.class(f.Location.Class, "")

	m := s.method(ci, f.Location.Method)
	if m == nil {
		return nil, errors.New("unknown method")
	}

	vars, err := s.conn.VariableTable(ci.id, m.ID)
	if jdwp.IsCode(err, jdwp.ErrAbsentInformation) || (err == nil && len(vars) == 0) {
		return s.argVariables(th, f, m)
	}

	if err != nil {
		return nil, err
	}

	var (
		reqs  []jdwp.SlotReq
		names []string
	)

	for _, v := range vars {
		if v.Signature != "" && f.Location.Index >= v.Index && f.Location.Index < v.Index+uint64(v.Length) {
			reqs = append(reqs, jdwp.SlotReq{Slot: v.Slot, Tag: v.Signature[0]})
			names = append(names, v.Name)
		}
	}

	return s.slotVariables(th, f, reqs, names)
}

func (s *Session) argVariables(th jdwp.ThreadID, f *jdwp.Frame, m *methodInfo) ([]Variable, error) {
	types := argTypes(m.Signature)
	reqs := make([]jdwp.SlotReq, 0, len(types))
	names := make([]string, 0, len(types))

	slot := 1
	if m.Mod&jdwp.ModStatic != 0 {
		slot = 0
	}

	for i, t := range types {
		reqs = append(reqs, jdwp.SlotReq{Slot: conv.Int32(slot), Tag: t[0]})
		names = append(names, fmt.Sprintf("arg%d", i))
		slot += slotWidth(t)
	}

	return s.slotVariables(th, f, reqs, names)
}

func (s *Session) slotVariables(th jdwp.ThreadID, f *jdwp.Frame, reqs []jdwp.SlotReq, names []string) ([]Variable, error) {
	if len(reqs) == 0 {
		return []Variable{}, nil
	}

	vals, err := s.conn.FrameValues(th, f.ID, reqs)
	if err != nil {
		// One unreadable slot fails the whole request: ColdFusion's classes carry
		// variable ranges javac would not, so a slot can be in range yet unset or
		// of another type. Ask for each alone and skip those the VM refuses.
		out := make([]Variable, 0, len(reqs))

		for i, r := range reqs {
			one, err1 := s.conn.FrameValues(th, f.ID, []jdwp.SlotReq{r})
			if err1 != nil || len(one) != 1 {
				continue
			}

			out = append(out, s.describe(th, names[i], one[0]))
		}

		if len(out) == 0 {
			return nil, err
		}

		return out, nil
	}

	out := make([]Variable, 0, min(len(vals), len(names)))
	for i, v := range vals {
		if i >= len(names) {
			break
		}

		out = append(out, s.describe(th, names[i], v))
	}

	return out, nil
}

// SetValue assigns a value to a variable: a struct key (`variables.x`,
// `url["id"]`) or an array element, whose index may be computed (`items[i]`).
// An unscoped name is set where CFML would set it (see container). The value is read as a CFML literal: 5 is a number, true a
// boolean, "5" (quoted) a string, and bare text a string (see literalValue).
func (s *Session) SetValue(t ThreadID, frame int, expr, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(t)
	if err != nil {
		return err
	}

	e, err := parseExpr(expr)
	if err != nil {
		return err
	}

	if e.kind != exPath {
		return errors.New("only a variable can be set, such as variables.total or user.roles[2]")
	}

	if len(e.parts) == 1 && IsScope(e.parts[0].seg.name) {
		return errors.New("cannot replace a whole scope")
	}

	parent, last, err := s.evaluator(st.thread, frame).container(e)
	if err != nil {
		return err
	}

	return s.assign(st.thread, parent, last, value)
}

// container finds what holds the variable a path names, and its key or index
// there. A name with no scope is where assigning to it would put it: the
// function's local or arguments scope when that has it, else VARIABLES.
func (ev *evaluator) container(e *expr) (jdwp.Value, segment, error) {
	last := e.parts[len(e.parts)-1]
	seg := last.seg

	if last.dyn != nil {
		var err error
		if seg, err = ev.dynamicSegment(last.dyn); err != nil {
			return jdwp.Value{}, segment{}, err
		}
	}

	// `q.tags[2]` is a cell of a query, not an element of the current row's.
	// A non-row-index member like `q.meta.k` addresses a key inside the
	// current row's struct value and may be set or watched normally.
	if n := len(e.parts); n > 2 {
		if _, indexed := rowIndex(seg); indexed {
			if q, err := ev.path(&expr{kind: exPath, parts: e.parts[:n-2]}); err == nil && ev.s.holdsQuery(q) {
				return jdwp.Value{}, segment{}, errors.New("a query's cells can be read, not set or watched")
			}
		}
	}

	if len(e.parts) > 1 {
		parent, err := ev.path(&expr{kind: exPath, parts: e.parts[:len(e.parts)-1]})

		return parent, seg, err
	}

	for _, name := range []string{"LOCAL", "ARGUMENTS"} {
		scope, err := ev.s.scope(ev.th, ev.frame, name)
		if err != nil || scope.IsNull() {
			continue
		}

		if _, found, err := ev.s.lookupKey(ev.th, scope, seg.name); err == nil && found {
			return scope, seg, nil
		}
	}

	parent, err := ev.s.scope(ev.th, ev.frame, "VARIABLES")

	return parent, seg, err
}

func (s *Session) assign(th jdwp.ThreadID, parent jdwp.Value, last segment, value string) error {
	if parent.IsNull() || !parent.IsObject() {
		return errors.New("can only set a key of a struct or an element of an array")
	}

	val, err := s.literalValue(th, value)
	if err != nil {
		return err
	}

	rt, err := s.conn.ObjectType(parent.Obj)
	if err != nil {
		return err
	}

	switch s.kindOf(s.class(rt, "")) {
	case kindMap:
		key := last.name
		if last.isIndex {
			key = strconv.Itoa(last.index)
		} else if !last.quoted {
			key = strings.ToUpper(key) // as CFML stores a dotted key
		}

		k, err := s.newString(th, key)
		if err != nil {
			return err
		}

		_, err = s.invoke(th, parent.Obj, "put", "(Ljava/lang/Object;Ljava/lang/Object;)", k, val)

		return err
	case kindList:
		if !last.isIndex || last.index < 1 {
			return errors.New("an array element is set by index, from 1")
		}

		_, err = s.invoke(th, parent.Obj, "set", "(ILjava/lang/Object;)", jdwp.IntValue(conv.Int32(last.index-1)), val)

		return err
	case kindScalar, kindObject:
	}

	return errors.New("can only set a key of a struct or an element of an array")
}

// ---- conditions -------------------------------------------------------------

// Condition is a breakpoint condition: a CFML expression (see expr.go), such
// as `url.id eq 5`, `arrayLen(items) gt 3 and user.name contains "Ada"`.
// A condition of the simple shape `<path> <op> <value>` also fills Expr, Op
// and Literal, which Holds judges from the path's text.
type Condition struct {
	Expr    string
	Op      string
	Literal string
	src     string
	ast     *expr
}

var condOps = map[string]string{
	"==": "eq", "eq": "eq", "is": "eq", "!=": "neq", "neq": "neq", "<>": "neq",
	">": "gt", "gt": "gt", "<": "lt", "lt": "lt", ">=": "gte", "gte": "gte",
	"<=": "lte", "lte": "lte", "contains": "contains",
}

// ParseCondition reads a CFML expression. Comparisons may be written as
// operators (eq, neq, gt, lt, gte, lte, contains, is) or symbols (==, !=, >,
// <, >=, <=), joined with and, or, not. A bare path is true when its value is
// truthy, as CFML judges one; a bare word on the right of a comparison is the
// text itself when no variable has that name (`msg contains boom`).
func ParseCondition(text string) (*Condition, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("empty condition")
	}

	e, perr := parseExpr(text)
	if perr != nil {
		// `name eq Ada Lovelace`: an unquoted value of several words.
		if c, err := parseWordCondition(text); err == nil {
			return c, nil
		}

		return nil, perr
	}

	// `id eq abc-123`, `date eq 2024-01-01`: three words whose value is a
	// subtraction as an expression is text as the old reader took it.
	if f := strings.Fields(text); len(f) == 3 && e.kind == exBinary && condOpsNormal(e.op) != "" &&
		e.args[1].kind == exBinary && (e.args[1].op == "-" || e.args[1].op == "+") {
		if c, err := parseWordCondition(text); err == nil {
			return c, nil
		}
	}

	c := &Condition{src: text, ast: e}
	c.simpleShape()

	return c, nil
}

// simpleShape fills Expr, Op and Literal when the condition is a path, or a
// path compared with a literal.
func (c *Condition) simpleShape() {
	e := c.ast

	if e.static() {
		c.Expr = e.raw

		return
	}

	if e.kind != exBinary || e.op == "ncontains" || e.op == "&" || condOpsNormal(e.op) == "" || !e.args[0].static() {
		return
	}

	lit := e.args[1]

	switch {
	case lit.kind == exLit && lit.lit.kind == cfStr:
		c.Literal = lit.lit.s
	case lit.kind == exLit && lit.lit.kind == cfNum:
		c.Literal = formatNum(lit.lit.n)
	case lit.bare():
		c.Literal = lit.raw
	default:
		return
	}

	c.Expr, c.Op = e.args[0].raw, e.op
}

// condOpsNormal returns op when it is a comparison Holds knows.
func condOpsNormal(op string) string {
	if _, ok := compareOps[op]; ok {
		return op
	}

	return ""
}

// parseWordCondition reads `<path> <op> <value words>`.
func parseWordCondition(text string) (*Condition, error) {
	f := strings.Fields(text)
	if len(f) == 0 {
		return nil, errors.New("empty condition")
	}

	if len(f) == 1 {
		if _, err := parsePath(f[0]); err != nil {
			return nil, err
		}

		return &Condition{Expr: f[0], src: text}, nil
	}

	op, ok := condOps[strings.ToLower(f[1])]
	if !ok || len(f) < 3 {
		return nil, fmt.Errorf("condition %q: expected <expr> <op> <value>", text)
	}

	lit := strings.Join(f[2:], " ")
	if len(lit) >= 2 && (lit[0] == '"' || lit[0] == '\'') && lit[len(lit)-1] == lit[0] {
		lit = lit[1 : len(lit)-1]
	}

	if _, err := parsePath(f[0]); err != nil {
		return nil, err
	}

	return &Condition{Expr: f[0], Op: op, Literal: lit, src: text}, nil
}

// String writes the condition as ParseCondition reads it.
func (c *Condition) String() string {
	switch {
	case c.Op != "":
		return fmt.Sprintf("%s %s %q", c.Expr, c.Op, c.Literal)
	case c.Expr != "":
		return c.Expr
	}

	return c.src
}

// Holds reports whether the condition is true of a value's text.
func (c *Condition) Holds(text string) bool {
	if c.Op == "" {
		return truthy(text)
	}

	if c.Op == "contains" {
		return containsFold(text, c.Literal)
	}

	cmp := compareCF(text, c.Literal)

	switch c.Op {
	case "eq":
		return cmp == 0
	case "neq":
		return cmp != 0
	case "gt":
		return cmp > 0
	case "lt":
		return cmp < 0
	case "gte":
		return cmp >= 0
	case "lte":
		return cmp <= 0
	}

	return false
}

// compareCF compares as CFML does: numerically when both sides are numbers,
// otherwise as strings, ignoring case.
func compareCF(a, b string) int {
	x, errA := strconv.ParseFloat(strings.TrimSpace(a), 64)
	y, errB := strconv.ParseFloat(strings.TrimSpace(b), 64)

	if errA == nil && errB == nil && !math.IsNaN(x) && !math.IsInf(x, 0) && !math.IsNaN(y) && !math.IsInf(y, 0) {
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}

		return 0
	}

	return strings.Compare(strings.ToLower(a), strings.ToLower(b))
}

func truthy(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "false", "no", "0":
		return false
	}

	if f, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil {
		return f != 0
	}

	return true
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// evalCondition judges a breakpoint's condition in the stopped thread's top
// frame. The caller holds mu.
func (s *Session) evalCondition(th jdwp.ThreadID, c *Condition) (bool, error) {
	if c.ast != nil {
		ev := s.evaluator(th, 0)

		v, err := ev.eval(c.ast)
		if err != nil {
			return false, fmt.Errorf("condition %s: %w", c, err)
		}

		return ev.truth(v), nil
	}

	v, err := s.evalPath(th, 0, c.Expr)
	if err != nil {
		return false, fmt.Errorf("condition %s: %w", c, err)
	}

	text, err := s.text(th, v)
	if err != nil {
		return false, err
	}

	return c.Holds(text), nil
}
