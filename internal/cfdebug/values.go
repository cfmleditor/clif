package cfdebug

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/jdwp"
)

// Variable is a value in the server, described for display. A struct, an
// array or a Java object can be expanded: Ref is non-zero and Children lists
// what it holds. A Ref is valid until its thread resumes.
type Variable struct {
	Name  string
	Value string
	// Type is "string", "number", "boolean", "null", "struct", "array", or
	// a Java class name.
	Type string
	val  jdwp.Value
	Ref  uint64
	// Len counts a struct's keys or an array's elements, -1 otherwise.
	Len int
}

type valueKind int

const (
	kindObject valueKind = iota
	kindMap
	kindList
	kindScalar
)

// MaxShown caps the entries a single container expansion reads.
const MaxShown = 500

const maxShown = MaxShown

var scalarTypes = []string{
	"Ljava/lang/Number;", "Ljava/lang/Boolean;", "Ljava/lang/Character;",
	"Ljava/lang/CharSequence;", "Ljava/util/Date;", "Ljava/time/temporal/Temporal;",
	"Ljava/util/UUID;",
}

func (s *Session) kindOf(ci *classInfo) valueKind {
	sup := s.supertypes(ci)

	switch {
	case sup["Ljava/util/Map;"]:
		return kindMap
	case sup["Ljava/util/List;"]:
		return kindList
	}

	for _, t := range scalarTypes {
		if sup[t] {
			return kindScalar
		}
	}

	return kindObject
}

// invoke runs an instance method on obj in a stopped thread. Results are
// kept from garbage collection until the thread resumes.
func (s *Session) invoke(th, obj jdwp.ObjectID, name, sigPrefix string, args ...jdwp.Value) (jdwp.Value, error) {
	rt, err := s.conn.ObjectType(obj)
	if err != nil {
		return jdwp.Value{}, err
	}

	ci := s.class(rt, "")

	owner, m := s.findMethod(ci, name, sigPrefix)
	if m == nil {
		return jdwp.Value{}, fmt.Errorf("%s has no method %s", className(s.classSig(ci)), name)
	}

	s.invoking.Store(uint64(th))
	ret, exc, err := s.conn.InvokeMethod(&jdwp.Invocation{
		Object: obj, Thread: th, Class: owner.id, Method: m.ID, Args: args,
		Options: jdwp.InvokeSingleThreaded,
	})
	s.invoking.Store(0)

	if err != nil {
		return jdwp.Value{}, err
	}

	if exc != 0 {
		s.pin(th, exc)

		erc, err := s.conn.ObjectType(exc)
		if err != nil || erc == 0 {
			return jdwp.Value{}, fmt.Errorf("%s() threw an exception", name)
		}

		return jdwp.Value{}, fmt.Errorf("%s() threw %s", name, className(s.classSig(s.class(erc, ""))))
	}

	if ret.IsObject() {
		s.pin(th, ret.Obj)
	}

	return ret, nil
}

func (s *Session) newString(th jdwp.ObjectID, text string) (jdwp.Value, error) {
	id, err := s.conn.CreateString(text)
	if err != nil {
		return jdwp.Value{}, err
	}

	s.pin(th, id)

	return jdwp.ObjectValue(jdwp.TagString, id), nil
}

// text returns a value as CFML would print it: a string's characters, a
// number's digits, an object's toString().
func (s *Session) text(th jdwp.ObjectID, v jdwp.Value) (string, error) {
	switch {
	case !v.IsObject():
		return v.PrimitiveString(), nil
	case v.IsNull():
		return "", nil
	case v.Tag == jdwp.TagString:
		return s.conn.StringValue(v.Obj)
	}

	r, err := s.invoke(th, v.Obj, "toString", "()Ljava/lang/String;")
	if err != nil {
		return "", err
	}

	if r.IsNull() {
		return "", nil
	}

	return s.conn.StringValue(r.Obj)
}

func (s *Session) size(th, obj jdwp.ObjectID) int {
	r, err := s.invoke(th, obj, "size", "()I")
	if err != nil {
		return -1
	}

	n, ok := r.Int32()
	if !ok {
		return -1
	}

	return int(n)
}

// describe summarises a value.
func (s *Session) describe(th jdwp.ObjectID, name string, v jdwp.Value) Variable {
	out := Variable{Name: name, val: v, Len: -1}

	switch {
	case !v.IsObject():
		out.Value = v.PrimitiveString()
		out.Type = primType(v.Tag)

		return out
	case v.IsNull():
		out.Type, out.Value = "null", "[null]"

		return out
	case v.Tag == jdwp.TagString:
		text, err := s.conn.StringValue(v.Obj)
		out.Type, out.Value = "string", QuoteCFML(text)

		if err != nil {
			out.Value = "<" + err.Error() + ">"
		}

		return out
	}

	s.describeObject(th, &out)

	return out
}

func primType(tag byte) string {
	switch tag {
	case jdwp.TagBoolean:
		return "boolean"
	case jdwp.TagChar:
		return "char"
	}

	return "number"
}

func (s *Session) describeObject(th jdwp.ObjectID, out *Variable) {
	obj := out.val.Obj

	rt, err := s.conn.ObjectType(obj)
	if err != nil {
		out.Type, out.Value = "object", "<"+err.Error()+">"

		return
	}

	ci := s.class(rt, "")
	sig := s.classSig(ci)
	out.Type = className(sig)

	if strings.HasPrefix(sig, "[") {
		n, _ := s.conn.ArrayLength(obj)
		out.Value, out.Ref, out.Len = fmt.Sprintf("%s[%d]", className(sig[1:]), n), uint64(obj), n

		return
	}

	// A function (UDF) is a class named for its template and, after $func, its
	// own name: cfkernel2ecfc242478162$funcGETCORE.
	if _, name, ok := strings.Cut(out.Type, "$func"); ok && name != "" {
		out.Type, out.Value = "function", "function "+strings.TrimPrefix(name, "_")

		return
	}

	switch s.kindOf(ci) {
	case kindMap:
		out.Len = s.size(th, obj)
		out.Type, out.Value, out.Ref = "struct", fmt.Sprintf("struct [%d keys]", out.Len), uint64(obj)

		return
	case kindList:
		out.Len = s.size(th, obj)
		out.Type, out.Value, out.Ref = "array", fmt.Sprintf("array [%d]", out.Len), uint64(obj)

		return
	case kindScalar:
		out.Value, _ = s.text(th, out.val)
		out.Value = wholeNumber(out.Type, out.Value)

		return
	case kindObject:
	}

	if s.isQuery(ci) {
		s.describeQuery(th, out)

		return
	}

	text, err := s.text(th, out.val)
	if err != nil {
		text = out.Type
	}

	out.Value, out.Ref = truncate(text, 200), uint64(obj)
}

// wholeNumber drops the ".0" Java prints after a whole double, since CFML
// numbers are untyped and 4 is how its author wrote it.
func wholeNumber(typ, text string) string {
	if typ == "Double" || typ == "Float" || typ == "java.lang.Double" || typ == "java.lang.Float" {
		if t, ok := strings.CutSuffix(text, ".0"); ok {
			return t
		}
	}

	return text
}

func truncate(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n]) + "…"
	}

	return text
}

// Children lists what an expandable Variable holds: a struct's keys, an
// array's elements (named [1], [2], ... as CFML indexes them), or a Java
// object's fields. At most limit entries are read (0: a default cap).
func (s *Session) Children(t ThreadID, ref uint64, limit int) ([]Variable, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(t)
	if err != nil {
		return nil, err
	}

	return s.children(st.thread, jdwp.ObjectValue(jdwp.TagObject, jdwp.ObjectID(ref)), limit)
}

func (s *Session) children(th jdwp.ObjectID, v jdwp.Value, limit int) ([]Variable, error) {
	if limit <= 0 || limit > maxShown {
		limit = maxShown
	}

	if v.IsNull() || !v.IsObject() {
		return nil, nil
	}

	rt, err := s.conn.ObjectType(v.Obj)
	if err != nil {
		return nil, err
	}

	ci := s.class(rt, "")
	if sig := s.classSig(ci); strings.HasPrefix(sig, "[") {
		return s.arrayChildren(th, v.Obj, limit)
	}

	switch s.kindOf(ci) {
	case kindMap:
		return s.mapChildren(th, v.Obj, limit)
	case kindList:
		arr, err := s.invoke(th, v.Obj, "toArray", "()[Ljava/lang/Object;")
		if err != nil {
			return nil, err
		}

		return s.arrayChildren(th, arr.Obj, limit)
	case kindScalar:
		return nil, nil
	case kindObject:
	}

	if s.isQuery(ci) {
		return s.queryChildren(th, v.Obj, limit)
	}

	return s.fieldChildren(th, v.Obj, ci, limit)
}

func (s *Session) arrayChildren(th, arr jdwp.ObjectID, limit int) ([]Variable, error) {
	n, err := s.conn.ArrayLength(arr)
	if err != nil {
		return nil, err
	}

	vals, err := s.conn.ArrayValues(arr, 0, min(n, limit))
	if err != nil {
		return nil, err
	}

	out := make([]Variable, 0, len(vals))
	for i, v := range vals {
		out = append(out, s.describe(th, fmt.Sprintf("[%d]", i+1), v))
	}

	return out, nil
}

type entry struct {
	key   string
	value jdwp.Value
}

// findEntry scans a java.util.Map's entries for a case-insensitive key match,
// stopping immediately when found instead of materializing every entry.
func (s *Session) findEntry(th, m jdwp.ObjectID, key string) (jdwp.Value, bool, error) {
	set, err := s.invoke(th, m, "entrySet", "()Ljava/util/Set;")
	if err != nil {
		return jdwp.Value{}, false, err
	}

	arr, err := s.invoke(th, set.Obj, "toArray", "()[Ljava/lang/Object;")
	if err != nil {
		return jdwp.Value{}, false, err
	}

	n, err := s.conn.ArrayLength(arr.Obj)
	if err != nil {
		return jdwp.Value{}, false, err
	}

	vals, err := s.conn.ArrayValues(arr.Obj, 0, min(n, maxShown))
	if err != nil {
		return jdwp.Value{}, false, err
	}

	for _, e := range vals {
		k, err := s.invoke(th, e.Obj, "getKey", "()Ljava/lang/Object;")
		if err != nil {
			return jdwp.Value{}, false, err
		}

		kstr, _ := s.text(th, k)
		if strings.EqualFold(kstr, key) {
			val, err := s.invoke(th, e.Obj, "getValue", "()Ljava/lang/Object;")
			if err != nil {
				return jdwp.Value{}, false, err
			}

			return val, true, nil
		}
	}

	return jdwp.Value{}, false, nil
}

// entries reads a java.util.Map's entries, at most limit of them.
func (s *Session) entries(th, m jdwp.ObjectID, limit int) ([]entry, error) {
	set, err := s.invoke(th, m, "entrySet", "()Ljava/util/Set;")
	if err != nil {
		return nil, err
	}

	arr, err := s.invoke(th, set.Obj, "toArray", "()[Ljava/lang/Object;")
	if err != nil {
		return nil, err
	}

	n, err := s.conn.ArrayLength(arr.Obj)
	if err != nil {
		return nil, err
	}

	vals, err := s.conn.ArrayValues(arr.Obj, 0, min(n, limit))
	if err != nil {
		return nil, err
	}

	out := make([]entry, 0, len(vals))

	for _, e := range vals {
		k, err := s.invoke(th, e.Obj, "getKey", "()Ljava/lang/Object;")
		if err != nil {
			return nil, err
		}

		val, err := s.invoke(th, e.Obj, "getValue", "()Ljava/lang/Object;")
		if err != nil {
			return nil, err
		}

		key, _ := s.text(th, k)
		out = append(out, entry{key: key, value: val})
	}

	return out, nil
}

func (s *Session) mapChildren(th, m jdwp.ObjectID, limit int) ([]Variable, error) {
	es, err := s.entries(th, m, limit)
	if err != nil {
		return nil, err
	}

	out := make([]Variable, 0, len(es))
	for _, e := range es {
		out = append(out, s.describe(th, e.key, e.value))
	}

	return out, nil
}

func (s *Session) fieldChildren(th, obj jdwp.ObjectID, ci *classInfo, limit int) ([]Variable, error) {
	var out []Variable

	for _, c := range s.hierarchy(ci) {
		var ids []jdwp.FieldID

		var names []string

		for _, f := range s.fields(c) {
			if f.Mod&jdwp.ModStatic == 0 {
				ids = append(ids, f.ID)
				names = append(names, f.Name)
			}
		}

		if len(ids) == 0 {
			continue
		}

		vals, err := s.conn.ObjectValues(obj, ids)
		if err != nil {
			return out, err
		}

		for i, v := range vals {
			if len(out) >= limit || i >= len(names) {
				return out, nil
			}

			out = append(out, s.describe(th, names[i], v))
		}
	}

	return out, nil
}

const maxDumpDepth = 8

// Dump renders a Variable and, to depth levels, what it holds, indented,
// in the spirit of <cfdump>.
func (s *Session) Dump(t ThreadID, v *Variable, depth int) (string, error) {
	if v == nil {
		return "", nil
	}

	depth = min(depth, maxDumpDepth)

	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(t)
	if err != nil {
		return "", err
	}

	var b strings.Builder

	budget := maxDumpNodes

	s.dump(&b, st.thread, v, depth, "", map[jdwp.ObjectID]bool{}, &budget)

	return b.String(), nil
}

const maxDumpNodes = 2000

func (s *Session) dump(b *strings.Builder, th jdwp.ObjectID, v *Variable, depth int, indent string, seen map[jdwp.ObjectID]bool, budget *int) {
	if *budget <= 0 {
		fmt.Fprintf(b, "%s… <truncated>\n", indent)

		return
	}

	*budget--

	fmt.Fprintf(b, "%s%s = %s", indent, v.Name, v.Value)

	if v.Ref == 0 || depth <= 0 {
		b.WriteString("\n")

		return
	}

	if v.val.Obj != 0 {
		if seen[v.val.Obj] {
			b.WriteString(" <cycle>\n")

			return
		}

		seen[v.val.Obj] = true

		defer delete(seen, v.val.Obj)
	}

	b.WriteString("\n")

	kids, err := s.children(th, v.val, 0)
	if err != nil {
		fmt.Fprintf(b, "%s  <%v>\n", indent, err)

		return
	}

	for i := range kids {
		if *budget <= 0 {
			fmt.Fprintf(b, "%s  … <truncated>\n", indent)

			return
		}

		s.dump(b, th, &kids[i], depth-1, indent+"  ", seen, budget)
	}

	if v.Len > len(kids) {
		fmt.Fprintf(b, "%s  … %d more\n", indent, v.Len-len(kids))
	}
}

// literalValue turns the text of a `set` into the value CFML would hold for
// it: a quoted string is a String (without the quotes), true and false a
// Boolean, a number a Double (what Adobe ColdFusion keeps a number as), and
// anything else the text itself as a String.
func (s *Session) literalValue(th jdwp.ThreadID, text string) (jdwp.Value, error) {
	text = strings.TrimSpace(text)

	if len(text) >= 2 && (text[0] == '"' || text[0] == '\'') && text[len(text)-1] == text[0] {
		return s.newString(th, unquoteCFML(text))
	}

	switch strings.ToLower(text) {
	case "true":
		return s.box(th, "Ljava/lang/Boolean;", "(Z)", jdwp.BooleanValue(true))
	case "false":
		return s.box(th, "Ljava/lang/Boolean;", "(Z)", jdwp.BooleanValue(false))
	}

	// Only a number that prints back as typed is one: 007, +5, 1e5 and 1.50 are
	// kept as the text they were (a zip code, a code), quote-free.
	if f, ok := cfmlNumber(text); ok && strconv.FormatFloat(f, 'f', -1, 64) == text {
		return s.box(th, "Ljava/lang/Double;", "(D)", jdwp.DoubleValue(f))
	}

	return s.newString(th, text)
}

// QuoteCFML writes text as a CFML string literal: a quote inside it is doubled
// and nothing else changes, so what is shown can be edited and set again.
func QuoteCFML(text string) string {
	return `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
}

// unquoteCFML strips the quotes of a CFML string literal and un-doubles a
// quote inside it (`"say ""hi"""`).
func unquoteCFML(lit string) string {
	q := string(lit[0])

	return strings.ReplaceAll(lit[1:len(lit)-1], q+q, q)
}

// cfmlNumber reads a decimal number as CFML writes one. It refuses what
// strconv would take but CFML would not read as a number: hex, "inf", "nan",
// digit separators.
func cfmlNumber(text string) (float64, bool) {
	if text == "" || strings.Trim(text, "0123456789+-.eE") != "" {
		return 0, false
	}

	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}

	return f, true
}

// box calls a static valueOf on a wrapper class (Double, Boolean) in the
// stopped thread, which is how a primitive becomes the object a CF struct
// holds.
func (s *Session) box(th jdwp.ThreadID, sig, argSig string, arg jdwp.Value) (jdwp.Value, error) {
	classes, err := s.conn.ClassesBySignature(sig)
	if err != nil || len(classes) == 0 {
		return jdwp.Value{}, fmt.Errorf("%s is not loaded in the server", className(sig))
	}

	ci := s.class(classes[0].ID, sig)

	owner, m := s.findMethod(ci, "valueOf", argSig)
	if m == nil {
		return jdwp.Value{}, fmt.Errorf("%s has no valueOf%s", className(sig), argSig)
	}

	s.invoking.Store(uint64(th))
	ret, exc, err := s.conn.InvokeStatic(&jdwp.Invocation{
		Thread: th, Class: owner.id, Method: m.ID, Args: []jdwp.Value{arg},
		Options: jdwp.InvokeSingleThreaded,
	})
	s.invoking.Store(0)

	if err != nil {
		return jdwp.Value{}, err
	}

	if exc != 0 {
		s.pin(th, exc)

		return jdwp.Value{}, fmt.Errorf("%s.valueOf threw", className(sig))
	}

	if ret.IsObject() {
		s.pin(th, ret.Obj)
	}

	return ret, nil
}
