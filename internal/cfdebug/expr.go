package cfdebug

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cfmleditor/clif/internal/jdwp"
)

// A CFML expression, as a breakpoint condition, a log message's {braces}, a
// watch or the debug console takes one: paths into the stopped frame's scopes
// (`user.roles[i]`), literals, arithmetic, comparison (eq, ==, contains…),
// and, or and not, and a set of functions that are computed here from what
// the paths hold (len, arrayLen, structKeyExists, …). Nothing is run in the
// server but the reads a path needs: a function the debugger does not know is
// refused, not called.

type exprKind int

const (
	exLit exprKind = iota
	exPath
	exCall
	exUnary
	exBinary
)

// pathPart is one step of a path: a fixed segment, or an expression whose
// value picks the index or key (`items[i]`).
type pathPart struct {
	dyn *expr
	seg segment
}

type expr struct {
	lit   cfVal
	raw   string // the path's own text
	op    string // an operator's normal form, or a function's lower-case name
	parts []pathPart
	args  []*expr
	kind  exprKind
}

// static reports whether e is a path with no computed index.
func (e *expr) static() bool {
	if e.kind != exPath {
		return false
	}

	for _, p := range e.parts {
		if p.dyn != nil {
			return false
		}
	}

	return true
}

// bare reports whether e is one plain name, such as `boom`.
func (e *expr) bare() bool { return e.static() && len(e.parts) == 1 }

type cfKind int

const (
	cfNull cfKind = iota
	cfBool
	cfNum
	cfStr
	// cfObj is a struct, an array, a query or any other object: v holds it.
	cfObj
)

// cfVal is a value an expression computed or read.
type cfVal struct {
	s    string
	v    jdwp.Value
	n    float64
	kind cfKind
	b    bool
}

func numVal(n float64) cfVal { return cfVal{kind: cfNum, n: n} }
func strVal(s string) cfVal  { return cfVal{kind: cfStr, s: s} }
func boolVal(b bool) cfVal   { return cfVal{kind: cfBool, b: b} }
func formatNum(n float64) string {
	if n == math.Trunc(n) && math.Abs(n) < 1e15 {
		return strconv.FormatFloat(n, 'f', 0, 64)
	}

	return strconv.FormatFloat(n, 'g', -1, 64)
}

// ---- parsing ----------------------------------------------------------------

type exprParser struct {
	src   string
	pos   int
	depth int // recursions into ternary, not and unary
}

// maxExprDepth bounds how deeply an expression nests. An expression is typed by
// a person or an agent, and a stack overflow ends the process, debugger and all.
const maxExprDepth = 200

// enter counts one level of recursion; leave ends it.
func (p *exprParser) enter() error {
	p.depth++
	if p.depth > maxExprDepth {
		return fmt.Errorf("%q nests too deeply", truncate(p.src, 60))
	}

	return nil
}

func (p *exprParser) leave() { p.depth-- }

// parseExpr reads a CFML expression.
func parseExpr(src string) (*expr, error) {
	p := &exprParser{src: src}

	p.space()

	if p.pos >= len(p.src) {
		return nil, errors.New("empty expression")
	}

	e, err := p.ternary()
	if err != nil {
		return nil, err
	}

	p.space()

	if p.pos < len(p.src) {
		return nil, fmt.Errorf("unexpected %q in %q", truncate(p.src[p.pos:], 20), truncate(src, 60))
	}

	return e, nil
}

func (p *exprParser) space() {
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t' || p.src[p.pos] == '\n' || p.src[p.pos] == '\r') {
		p.pos++
	}
}

// word returns the identifier-shaped word at the position, without taking it.
func (p *exprParser) word() string {
	p.space()

	i := p.pos
	for i < len(p.src) && (isIdentByte(p.src[i]) || p.src[i] == '$') {
		i++
	}

	return p.src[p.pos:i]
}

// keyword takes the next word if it is one of ws (ignoring case).
func (p *exprParser) keyword(ws ...string) (string, bool) {
	w := strings.ToLower(p.word())
	if slices.Contains(ws, w) {
		p.pos += len(w)

		return w, true
	}

	return "", false
}

// symbol takes the next operator if it is one of ops, which are tried in the
// order given, so a longer one comes before one it starts with.
func (p *exprParser) symbol(ops ...string) (string, bool) {
	p.space()

	for _, op := range ops {
		if strings.HasPrefix(p.src[p.pos:], op) {
			p.pos += len(op)

			return op, true
		}
	}

	return "", false
}

// ternary reads `cond ? a : b` and the elvis `a ?: b` (a, unless it is null
// or undefined), the loosest operators.
func (p *exprParser) ternary() (*expr, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()

	cond, err := p.or()
	if err != nil {
		return nil, err
	}

	if _, ok := p.symbol("?:"); ok {
		other, err := p.ternary()
		if err != nil {
			return nil, err
		}

		return &expr{kind: exBinary, op: "elvis", args: []*expr{cond, other}}, nil
	}

	if _, ok := p.symbol("?"); !ok {
		return cond, nil
	}

	yes, err := p.ternary()
	if err != nil {
		return nil, err
	}

	if _, ok := p.symbol(":"); !ok {
		return nil, errors.New("a ? needs its : (cond ? a : b)")
	}

	no, err := p.ternary()
	if err != nil {
		return nil, err
	}

	return &expr{kind: exBinary, op: "ternary", args: []*expr{cond, yes, no}}, nil
}

func (p *exprParser) or() (*expr, error) {
	left, err := p.and()
	if err != nil {
		return nil, err
	}

	for {
		op, ok := p.keyword("or", "xor")
		if !ok {
			if _, ok = p.symbol("||"); !ok {
				return left, nil
			}

			op = "or"
		}

		right, err := p.and()
		if err != nil {
			return nil, err
		}

		left = &expr{kind: exBinary, op: op, args: []*expr{left, right}}
	}
}

func (p *exprParser) and() (*expr, error) {
	left, err := p.not()
	if err != nil {
		return nil, err
	}

	for {
		if _, ok := p.keyword("and"); !ok {
			if _, ok = p.symbol("&&"); !ok {
				return left, nil
			}
		}

		right, err := p.not()
		if err != nil {
			return nil, err
		}

		left = &expr{kind: exBinary, op: "and", args: []*expr{left, right}}
	}
}

func (p *exprParser) not() (*expr, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()

	p.space()

	negate := false

	if _, ok := p.keyword("not"); ok {
		negate = true
	} else if strings.HasPrefix(p.src[p.pos:], "!") && !strings.HasPrefix(p.src[p.pos:], "!=") {
		p.pos++
		negate = true
	}

	if negate {
		arg, err := p.not()
		if err != nil {
			return nil, err
		}

		return &expr{kind: exUnary, op: "not", args: []*expr{arg}}, nil
	}

	return p.compare()
}

// compareOps maps each spelling of a comparison to its normal form.
var compareOps = map[string]string{
	"eq": "eq", "==": "eq", "neq": "neq", "!=": "neq", "<>": "neq",
	"gt": "gt", ">": "gt", "gte": "gte", "ge": "gte", ">=": "gte",
	"lt": "lt", "<": "lt", "lte": "lte", "le": "lte", "<=": "lte",
	"contains": "contains",
}

func (p *exprParser) compareOp() (string, bool) {
	if sym, ok := p.symbol("==", "!=", "<>", "<=", ">=", "<", ">"); ok {
		return compareOps[sym], true
	}

	if w, ok := p.keyword("eq", "neq", "gt", "gte", "ge", "lt", "lte", "le", "contains"); ok {
		return compareOps[w], true
	}

	if _, ok := p.keyword("is"); ok {
		if _, not := p.keyword("not"); not {
			return "neq", true
		}

		return "eq", true
	}

	start := p.pos
	if _, ok := p.keyword("does"); ok {
		if _, not := p.keyword("not"); not {
			if _, c := p.keyword("contain"); c {
				return "ncontains", true
			}
		}

		p.pos = start

		return "", false
	}

	return "", false
}

func (p *exprParser) compare() (*expr, error) {
	left, err := p.concat()
	if err != nil {
		return nil, err
	}

	for {
		op, ok := p.compareOp()
		if !ok {
			return left, nil
		}

		right, err := p.concat()
		if err != nil {
			return nil, err
		}

		left = &expr{kind: exBinary, op: op, args: []*expr{left, right}}
	}
}

func (p *exprParser) concat() (*expr, error) {
	left, err := p.add()
	if err != nil {
		return nil, err
	}

	for {
		p.space()

		if !strings.HasPrefix(p.src[p.pos:], "&") || strings.HasPrefix(p.src[p.pos:], "&&") {
			return left, nil
		}

		p.pos++

		right, err := p.add()
		if err != nil {
			return nil, err
		}

		left = &expr{kind: exBinary, op: "&", args: []*expr{left, right}}
	}
}

// binaryLevel parses one left-associative level: next (op next)*.
func (p *exprParser) binaryLevel(next func() (*expr, error), words, syms []string) (*expr, error) {
	left, err := next()
	if err != nil {
		return nil, err
	}

	for {
		op, ok := p.symbol(syms...)
		if !ok {
			if op, ok = p.keyword(words...); !ok {
				return left, nil
			}
		}

		if op == "%" {
			op = "mod"
		}

		right, err := next()
		if err != nil {
			return nil, err
		}

		left = &expr{kind: exBinary, op: op, args: []*expr{left, right}}
	}
}

func (p *exprParser) add() (*expr, error) {
	return p.binaryLevel(p.mod, nil, []string{"+", "-"})
}

// CFML ranks ^, then * and /, then \, then MOD, then + and -.
func (p *exprParser) mod() (*expr, error) {
	return p.binaryLevel(p.intDiv, []string{"mod"}, []string{"%"})
}

func (p *exprParser) intDiv() (*expr, error) {
	return p.binaryLevel(p.mul, nil, []string{`\`})
}

func (p *exprParser) mul() (*expr, error) {
	return p.binaryLevel(p.pow, nil, []string{"*", "/"})
}

func (p *exprParser) pow() (*expr, error) {
	return p.binaryLevel(p.unary, nil, []string{"^"})
}

func (p *exprParser) unary() (*expr, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()

	if op, ok := p.symbol("-", "+"); ok {
		arg, err := p.unary()
		if err != nil {
			return nil, err
		}

		if op == "+" {
			return arg, nil
		}

		return &expr{kind: exUnary, op: "neg", args: []*expr{arg}}, nil
	}

	return p.primary()
}

func (p *exprParser) primary() (*expr, error) {
	p.space()

	if p.pos >= len(p.src) {
		return nil, fmt.Errorf("%q ends where a value was expected", truncate(p.src, 60))
	}

	switch c := p.src[p.pos]; {
	case c == '(':
		p.pos++

		e, err := p.ternary()
		if err != nil {
			return nil, err
		}

		if _, ok := p.symbol(")"); !ok {
			return nil, errors.New("missing )")
		}

		return e, nil
	case c == '"' || c == '\'':
		return p.str()
	case c >= '0' && c <= '9' || c == '.' && p.pos+1 < len(p.src) && p.src[p.pos+1] >= '0' && p.src[p.pos+1] <= '9':
		return p.number()
	case isIdentByte(c) || c == '$':
		return p.name()
	}

	return nil, fmt.Errorf("unexpected %q in %q", truncate(p.src[p.pos:], 20), truncate(p.src, 60))
}

func (p *exprParser) str() (*expr, error) {
	q := p.src[p.pos]

	var b strings.Builder

	for i := p.pos + 1; i < len(p.src); i++ {
		if p.src[i] != q {
			b.WriteByte(p.src[i])

			continue
		}

		if i+1 < len(p.src) && p.src[i+1] == q { // a doubled quote is one
			b.WriteByte(q)

			i++

			continue
		}

		p.pos = i + 1

		return &expr{kind: exLit, lit: strVal(b.String())}, nil
	}

	return nil, fmt.Errorf("unclosed quote in %q", truncate(p.src, 60))
}

func (p *exprParser) number() (*expr, error) {
	i := p.pos
	for i < len(p.src) && (p.src[i] >= '0' && p.src[i] <= '9' || p.src[i] == '.') {
		i++
	}

	if i < len(p.src) && (p.src[i] == 'e' || p.src[i] == 'E') {
		j := i + 1
		if j < len(p.src) && (p.src[j] == '+' || p.src[j] == '-') {
			j++
		}

		if j < len(p.src) && p.src[j] >= '0' && p.src[j] <= '9' {
			for j < len(p.src) && p.src[j] >= '0' && p.src[j] <= '9' {
				j++
			}

			i = j
		}
	}

	n, ok := cfmlNumber(p.src[p.pos:i])
	if !ok {
		return nil, fmt.Errorf("%q is not a number", p.src[p.pos:i])
	}

	p.pos = i

	return &expr{kind: exLit, lit: numVal(n)}, nil
}

// name reads what starts with a word: true, false, null, a function call, or
// a path.
func (p *exprParser) name() (*expr, error) {
	start := p.pos
	w := p.word()

	switch strings.ToLower(w) {
	case "true", "yes":
		p.pos += len(w)

		return &expr{kind: exLit, lit: boolVal(true)}, nil
	case "false", "no":
		p.pos += len(w)

		return &expr{kind: exLit, lit: boolVal(false)}, nil
	case "null":
		p.pos += len(w)

		return &expr{kind: exLit}, nil
	}

	p.pos += len(w)

	if p.pos < len(p.src) && p.src[p.pos] == '(' {
		return p.call(strings.ToLower(w))
	}

	parts := []pathPart{{seg: segment{name: w}}}

	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case '.':
			p.pos++

			member := p.word()
			if member == "" {
				return nil, fmt.Errorf("a name must follow the . in %q", truncate(p.src, 60))
			}

			p.pos += len(member)
			parts = append(parts, pathPart{seg: segment{name: member}})
		case '[':
			part, err := p.bracket()
			if err != nil {
				return nil, err
			}

			parts = append(parts, part)
		default:
			return &expr{kind: exPath, parts: parts, raw: p.src[start:p.pos]}, nil
		}
	}

	return &expr{kind: exPath, parts: parts, raw: p.src[start:p.pos]}, nil
}

// bracket reads [3], ["key"] or [anything computed] after a name.
func (p *exprParser) bracket() (pathPart, error) {
	if seg, next, err := parseBracket(p.src, p.pos); err == nil {
		p.pos = next

		return pathPart{seg: seg}, nil
	}

	if p.pos >= len(p.src) || p.src[p.pos] != '[' {
		return pathPart{}, fmt.Errorf("expected [ in %q", truncate(p.src, 60))
	}

	p.pos++ // consume '['
	p.space()

	if p.pos >= len(p.src) {
		return pathPart{}, fmt.Errorf("unclosed [ in %q", truncate(p.src, 60))
	}

	if p.src[p.pos] == ']' {
		return pathPart{}, errors.New("empty expression")
	}

	inner, err := p.ternary()
	if err != nil {
		return pathPart{}, err
	}

	p.space()

	if p.pos >= len(p.src) {
		return pathPart{}, fmt.Errorf("unclosed [ in %q", truncate(p.src, 60))
	}

	if p.src[p.pos] != ']' {
		return pathPart{}, fmt.Errorf("unexpected %q in %q", truncate(p.src[p.pos:], 20), truncate(p.src, 60))
	}

	p.pos++ // consume ']'

	return pathPart{dyn: inner}, nil
}

func (p *exprParser) call(name string) (*expr, error) {
	p.pos++ // (

	var args []*expr

	if _, ok := p.symbol(")"); ok {
		return &expr{kind: exCall, op: name}, nil
	}

	for {
		a, err := p.ternary()
		if err != nil {
			return nil, err
		}

		args = append(args, a)

		if _, ok := p.symbol(","); ok {
			continue
		}

		if _, ok := p.symbol(")"); !ok {
			return nil, fmt.Errorf("missing ) after the arguments of %s", name)
		}

		return &expr{kind: exCall, op: name, args: args}, nil
	}
}

// ---- evaluation -------------------------------------------------------------

// missingError is a key a struct lacks or an index an array does not reach.
type missingError struct{ msg string }

func (e *missingError) Error() string { return e.msg }

// isMissing reports whether err is a value that is not there (an undefined
// name, a missing key, an index past the end), as isNull and ?: read it.
func isMissing(err error) bool {
	var undef *undefinedError

	var miss *missingError

	return errors.As(err, &undef) || errors.As(err, &miss)
}

// undefinedError is a name that no scope holds.
type undefinedError struct{ name string }

func (e *undefinedError) Error() string { return "variable " + e.name + " is undefined" }

// evaluator reads and computes expressions in one frame of a stopped thread.
// The caller holds Session.mu.
type evaluator struct {
	s     *Session
	th    jdwp.ThreadID
	frame int
}

func (s *Session) evaluator(th jdwp.ThreadID, frame int) *evaluator {
	return &evaluator{s: s, th: th, frame: frame}
}

// path resolves a path to the JVM value it names.
func (ev *evaluator) path(e *expr) (jdwp.Value, error) {
	segs := make([]segment, 0, len(e.parts))

	for _, p := range e.parts {
		if p.dyn == nil {
			segs = append(segs, p.seg)

			continue
		}

		if len(segs) == 0 {
			return jdwp.Value{}, errors.New("an expression cannot start with [")
		}

		seg, err := ev.dynamicSegment(p.dyn)
		if err != nil {
			return jdwp.Value{}, err
		}

		segs = append(segs, seg)
	}

	return ev.s.evalSegs(ev.th, ev.frame, segs)
}

// lift turns a JVM value into what an expression computes with.
func (ev *evaluator) lift(v jdwp.Value) (cfVal, error) {
	switch {
	case v.IsNull():
		return cfVal{}, nil
	case !v.IsObject():
		if v.Tag == jdwp.TagBoolean {
			return boolVal(v.PrimitiveString() == "true"), nil
		}

		if v.Tag == jdwp.TagChar {
			return strVal(v.PrimitiveString()), nil
		}

		f, err := strconv.ParseFloat(v.PrimitiveString(), 64)
		if err != nil {
			return cfVal{}, err
		}

		return numVal(f), nil
	case v.Tag == jdwp.TagString:
		text, err := ev.s.conn.StringValue(v.Obj)

		return strVal(text), err
	}

	rt, err := ev.s.conn.ObjectType(v.Obj)
	if err != nil {
		return cfVal{}, err
	}

	ci := ev.s.class(rt, "")
	if ev.s.kindOf(ci) != kindScalar {
		return cfVal{kind: cfObj, v: v}, nil
	}

	text, err := ev.s.text(ev.th, v)
	if err != nil {
		return cfVal{}, err
	}

	if className(ev.s.classSig(ci)) == "java.lang.Boolean" {
		return boolVal(strings.EqualFold(text, "true")), nil
	}

	if ev.s.supertypes(ci)["Ljava/lang/Number;"] {
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return numVal(f), nil
		}
	}

	return strVal(text), nil
}

// text is a value as CFML would print it; an object shows its summary.
func (ev *evaluator) text(v cfVal) string {
	switch v.kind {
	case cfNull:
		return ""
	case cfBool:
		return strconv.FormatBool(v.b)
	case cfNum:
		return formatNum(v.n)
	case cfObj:
		return ev.s.describe(ev.th, "", v.v).Value
	case cfStr:
	}

	return v.s
}

func (ev *evaluator) number(v cfVal) (float64, error) {
	switch v.kind {
	case cfNum:
		return v.n, nil
	case cfBool:
		if v.b {
			return 1, nil
		}

		return 0, nil
	case cfStr:
		if f, ok := cfmlNumber(strings.TrimSpace(v.s)); ok {
			return f, nil
		}

		return 0, fmt.Errorf("%s is not a number", strconv.Quote(truncate(v.s, 40)))
	case cfNull:
		return 0, errors.New("a null value is not a number")
	case cfObj:
	}

	return 0, fmt.Errorf("%s is not a number", ev.text(v))
}

// truth judges a value as a CFML condition would.
func (ev *evaluator) truth(v cfVal) bool {
	switch v.kind {
	case cfNull:
		return false
	case cfBool:
		return v.b
	case cfNum:
		return v.n != 0
	case cfStr:
		return truthy(v.s)
	case cfObj:
	}

	return true
}

// compare orders two values as CFML does: numerically when both read as
// numbers (a boolean is 1 or 0), otherwise as text, ignoring case.
func (ev *evaluator) compare(a, b cfVal) int {
	x, errA := ev.number(a)
	y, errB := ev.number(b)

	if errA == nil && errB == nil {
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}

		return 0
	}

	if a.kind == cfBool && b.kind == cfStr || a.kind == cfStr && b.kind == cfBool {
		x, y := ev.truth(a), ev.truth(b)
		if x == y {
			return 0
		}

		if !x {
			return -1
		}

		return 1
	}

	return compareCF(ev.text(a), ev.text(b))
}

func (ev *evaluator) eval(e *expr) (cfVal, error) {
	switch e.kind {
	case exLit:
		return e.lit, nil
	case exPath:
		v, err := ev.path(e)
		if err != nil {
			return cfVal{}, err
		}

		return ev.lift(v)
	case exUnary:
		return ev.unary(e)
	case exCall:
		return ev.call(e)
	case exBinary:
		return ev.binary(e)
	}

	return cfVal{}, errors.New("unknown expression")
}

func (ev *evaluator) unary(e *expr) (cfVal, error) {
	a, err := ev.eval(e.args[0])
	if err != nil {
		return cfVal{}, err
	}

	if e.op == "not" {
		return boolVal(!ev.truth(a)), nil
	}

	n, err := ev.number(a)

	return numVal(-n), err
}

func (ev *evaluator) binary(e *expr) (cfVal, error) {
	switch e.op {
	case "ternary":
		c, err := ev.eval(e.args[0])
		if err != nil {
			return cfVal{}, err
		}

		if ev.truth(c) {
			return ev.eval(e.args[1])
		}

		return ev.eval(e.args[2])
	case "elvis":
		v, err := ev.eval(e.args[0])

		if isMissing(err) || err == nil && v.kind == cfNull {
			return ev.eval(e.args[1])
		}

		return v, err
	}

	// And and or read the right side only when the left does not decide.
	if e.op == "and" || e.op == "or" {
		l, err := ev.eval(e.args[0])
		if err != nil {
			return cfVal{}, err
		}

		if lt := ev.truth(l); lt == (e.op == "or") {
			return boolVal(lt), nil
		}

		r, err := ev.eval(e.args[1])

		return boolVal(ev.truth(r)), err
	}

	l, err := ev.eval(e.args[0])
	if err != nil {
		return cfVal{}, err
	}

	r, err := ev.eval(e.args[1])
	if err != nil {
		// A bare word on the right of a comparison is the text itself when no
		// variable has that name (`msg contains boom`).
		// A dotted word too (`file eq report.pdf`): no variable has the name.
		var undef *undefinedError
		if _, isCompare := compareOps[e.op]; (isCompare || e.op == "ncontains") && e.args[1].static() && errors.As(err, &undef) {
			r, err = strVal(e.args[1].raw), nil
		}

		if err != nil {
			return cfVal{}, err
		}
	}

	switch e.op {
	case "eq":
		return boolVal(ev.compare(l, r) == 0), nil
	case "neq":
		return boolVal(ev.compare(l, r) != 0), nil
	case "gt":
		return boolVal(ev.compare(l, r) > 0), nil
	case "gte":
		return boolVal(ev.compare(l, r) >= 0), nil
	case "lt":
		return boolVal(ev.compare(l, r) < 0), nil
	case "lte":
		return boolVal(ev.compare(l, r) <= 0), nil
	case "contains":
		return boolVal(containsFold(ev.text(l), ev.text(r))), nil
	case "ncontains":
		return boolVal(!containsFold(ev.text(l), ev.text(r))), nil
	case "&":
		return strVal(ev.text(l) + ev.text(r)), nil
	case "xor":
		return boolVal(ev.truth(l) != ev.truth(r)), nil
	}

	return ev.arithmetic(e.op, l, r)
}

func (ev *evaluator) arithmetic(op string, l, r cfVal) (cfVal, error) {
	x, err := ev.number(l)
	if err != nil {
		return cfVal{}, err
	}

	y, err := ev.number(r)
	if err != nil {
		return cfVal{}, err
	}

	switch op {
	case "+":
		return numVal(x + y), nil
	case "-":
		return numVal(x - y), nil
	case "*":
		return numVal(x * y), nil
	case "^":
		return numVal(math.Pow(x, y)), nil
	case "/", `\`, "mod":
		if y == 0 {
			return cfVal{}, errors.New("division by zero")
		}

		switch op {
		case "/":
			return numVal(x / y), nil
		case `\`:
			return numVal(math.Trunc(x / y)), nil
		}

		return numVal(math.Mod(x, y)), nil
	}

	return cfVal{}, fmt.Errorf("unknown operator %s", op)
}

// ---- functions --------------------------------------------------------------

// exprFunctions lists the functions an expression can call, for the message
// that refuses another.
const exprFunctions = "abs, arrayIsEmpty, arrayLen, ceiling, find, findNoCase, floor, int, isArray, isBoolean, " +
	"isDefined, isNull, isNumeric, isStruct, lcase, left, len, listLen, max, mid, min, right, round, " +
	"structCount, structIsEmpty, structKeyExists, trim, ucase, val"

// sizeOf counts a struct's keys, an array's or list's elements.
func (ev *evaluator) sizeOf(v cfVal) (int, error) {
	if v.kind != cfObj {
		return 0, errors.New("expected a struct or an array")
	}

	rt, err := ev.s.conn.ObjectType(v.v.Obj)
	if err != nil {
		return 0, err
	}

	if strings.HasPrefix(ev.s.classSig(ev.s.class(rt, "")), "[") {
		return ev.s.conn.ArrayLength(v.v.Obj)
	}

	n := ev.s.size(ev.th, v.v.Obj)
	if n < 0 {
		return 0, errors.New("its size cannot be read")
	}

	return n, nil
}

func (ev *evaluator) kindOfVal(v cfVal) valueKind {
	if v.kind != cfObj {
		return kindScalar
	}

	rt, err := ev.s.conn.ObjectType(v.v.Obj)
	if err != nil {
		return kindObject
	}

	ci := ev.s.class(rt, "")
	if strings.HasPrefix(ev.s.classSig(ci), "[") {
		return kindList
	}

	return ev.s.kindOf(ci)
}

func (ev *evaluator) call(e *expr) (cfVal, error) {
	switch e.op {
	case "isdefined", "isnull":
		return ev.isDefined(e)
	}

	args := make([]cfVal, len(e.args))

	for i, a := range e.args {
		v, err := ev.eval(a)
		if err != nil {
			return cfVal{}, err
		}

		args[i] = v
	}

	return ev.function(e.op, args)
}

// isDefined and isNull take a variable, not its value: an undefined one is
// the answer, not an error.
func (ev *evaluator) isDefined(e *expr) (cfVal, error) {
	if len(e.args) != 1 {
		return cfVal{}, fmt.Errorf("%s takes one argument", e.op)
	}

	arg := e.args[0]
	if e.op == "isdefined" && arg.kind == exLit && arg.lit.kind == cfStr {
		parsed, err := parseExpr(arg.lit.s)
		if err != nil || parsed.kind != exPath {
			return boolVal(false), nil //nolint:nilerr // not a variable name: not defined
		}

		arg = parsed
	}

	v, err := ev.eval(arg)
	if err != nil {
		if e.op == "isnull" && isMissing(err) || e.op == "isdefined" {
			return boolVal(e.op == "isnull"), nil
		}

		return cfVal{}, err
	}

	if e.op == "isnull" {
		return boolVal(v.kind == cfNull), nil
	}

	return boolVal(v.kind != cfNull), nil
}

func needArgs(name string, args []cfVal, lo, hi int) error {
	if len(args) < lo || len(args) > hi {
		if lo == hi {
			return fmt.Errorf("%s takes %d argument(s), not %d", name, lo, len(args))
		}

		return fmt.Errorf("%s takes %d to %d arguments, not %d", name, lo, hi, len(args))
	}

	return nil
}

var arity = map[string][2]int{
	"len": {1, 1}, "arraylen": {1, 1}, "structcount": {1, 1}, "arrayisempty": {1, 1}, "structisempty": {1, 1},
	"structkeyexists": {2, 2}, "isnumeric": {1, 1}, "isboolean": {1, 1}, "isarray": {1, 1}, "isstruct": {1, 1},
	"lcase": {1, 1}, "ucase": {1, 1}, "trim": {1, 1}, "left": {2, 2}, "right": {2, 2}, "mid": {3, 3},
	"find": {2, 2}, "findnocase": {2, 2}, "abs": {1, 1}, "ceiling": {1, 1}, "floor": {1, 1}, "int": {1, 1},
	"round": {1, 1}, "min": {2, 2}, "max": {2, 2}, "val": {1, 1}, "listlen": {1, 2},
}

func (ev *evaluator) function(name string, args []cfVal) (cfVal, error) {
	ar, ok := arity[name]
	if !ok {
		return cfVal{}, fmt.Errorf("%s() is not available in a debugger expression (available: %s)", name, exprFunctions)
	}

	if err := needArgs(name, args, ar[0], ar[1]); err != nil {
		return cfVal{}, err
	}

	switch name {
	case "len", "arraylen", "structcount", "arrayisempty", "structisempty":
		return ev.sizeFunction(name, args[0])
	case "structkeyexists":
		return ev.keyExists(args[0], ev.text(args[1]))
	case "isnumeric":
		_, err := ev.number(args[0])

		return boolVal(err == nil && args[0].kind != cfBool), nil
	case "isboolean":
		return boolVal(args[0].kind == cfBool || args[0].kind == cfStr && isBooleanWord(args[0].s)), nil
	case "isarray":
		return boolVal(ev.kindOfVal(args[0]) == kindList && args[0].kind == cfObj), nil
	case "isstruct":
		return boolVal(ev.kindOfVal(args[0]) == kindMap), nil
	case "lcase":
		return strVal(strings.ToLower(ev.text(args[0]))), nil
	case "ucase":
		return strVal(strings.ToUpper(ev.text(args[0]))), nil
	case "trim":
		return strVal(strings.TrimSpace(ev.text(args[0]))), nil
	case "left", "right", "mid", "find", "findnocase", "listlen":
		return ev.stringFunction(name, args)
	}

	return ev.numberFunction(name, args)
}

func isBooleanWord(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "false", "yes", "no":
		return true
	}

	return false
}

func (ev *evaluator) sizeFunction(name string, v cfVal) (cfVal, error) {
	if name == "len" && v.kind != cfObj {
		return numVal(float64(utf8.RuneCountInString(ev.text(v)))), nil
	}

	n, err := ev.sizeOf(v)
	if err != nil {
		return cfVal{}, fmt.Errorf("%s: %w", name, err)
	}

	if strings.HasSuffix(name, "isempty") {
		return boolVal(n == 0), nil
	}

	return numVal(float64(n)), nil
}

func (ev *evaluator) keyExists(m cfVal, key string) (cfVal, error) {
	if ev.kindOfVal(m) != kindMap || m.kind != cfObj {
		return cfVal{}, errors.New("structKeyExists takes a struct")
	}

	_, found, err := ev.s.lookupKey(ev.th, m.v, key)

	return boolVal(found), err
}

// stringFunction runs the functions that cut or search text.
func (ev *evaluator) stringFunction(name string, args []cfVal) (cfVal, error) {
	text := ev.text(args[0])
	runes := []rune(text)

	switch name {
	case "listlen":
		delim := ","
		if len(args) == 2 {
			delim = ev.text(args[1])
		}

		return numVal(float64(len(splitList(text, delim)))), nil
	case "find", "findnocase":
		hay, needle := ev.text(args[1]), text

		if name == "findnocase" {
			hay, needle = strings.ToLower(hay), strings.ToLower(needle)
		}

		i := strings.Index(hay, needle)
		if i < 0 || needle == "" {
			return numVal(0), nil
		}

		return numVal(float64(utf8.RuneCountInString(hay[:i]) + 1)), nil
	}

	n, err := ev.number(args[1])
	if err != nil {
		return cfVal{}, err
	}

	count := floatToInt(n)

	switch name {
	case "left":
		return strVal(string(runes[:clamp(count, 0, len(runes))])), nil
	case "right":
		return strVal(string(runes[len(runes)-clamp(count, 0, len(runes)):])), nil
	}

	length, err := ev.number(args[2]) // mid(text, start, count)
	if err != nil {
		return cfVal{}, err
	}

	start := clamp(count-1, 0, len(runes))
	end := clamp(start+floatToInt(length), start, len(runes))

	return strVal(string(runes[start:end])), nil
}

// splitList splits a CFML list; its elements are the non-empty pieces.
func splitList(list, delims string) []string {
	if delims == "" {
		delims = ","
	}

	return strings.FieldsFunc(list, func(r rune) bool { return strings.ContainsRune(delims, r) })
}

// floatToInt rounds toward zero, clamped so a huge value cannot overflow.
func floatToInt(f float64) int {
	if math.IsNaN(f) {
		return 0
	}

	return int(math.Max(-1e9, math.Min(1e9, f)))
}

func clamp(n, lo, hi int) int {
	return max(lo, min(n, hi))
}

func (ev *evaluator) numberFunction(name string, args []cfVal) (cfVal, error) {
	if name == "val" {
		f, ok := cfmlNumber(leadingNumber(ev.text(args[0])))
		if !ok {
			f = 0
		}

		return numVal(f), nil
	}

	nums := make([]float64, len(args))

	for i, a := range args {
		n, err := ev.number(a)
		if err != nil {
			return cfVal{}, fmt.Errorf("%s: %w", name, err)
		}

		nums[i] = n
	}

	switch name {
	case "abs":
		return numVal(math.Abs(nums[0])), nil
	case "ceiling":
		return numVal(math.Ceil(nums[0])), nil
	case "floor", "int":
		return numVal(math.Floor(nums[0])), nil
	case "round":
		return numVal(math.Round(nums[0])), nil
	case "min":
		return numVal(math.Min(nums[0], nums[1])), nil
	case "max":
		return numVal(math.Max(nums[0], nums[1])), nil
	}

	return cfVal{}, fmt.Errorf("%s() is not available in a debugger expression", name)
}

// leadingNumber is what val() reads: the number a string starts with.
func leadingNumber(s string) string {
	s = strings.TrimSpace(s)

	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.' || i == 0 && (s[i] == '-' || s[i] == '+')) {
		i++
	}

	return s[:i]
}

// ---- results, and log messages ---------------------------------------------

// variable describes a computed value for display.
func (ev *evaluator) variable(name string, v cfVal) Variable {
	switch v.kind {
	case cfObj:
		return ev.s.describe(ev.th, name, v.v)
	case cfNull:
		return Variable{Name: name, Type: "null", Value: "[null]", Len: -1}
	case cfBool:
		return Variable{Name: name, Type: "boolean", Value: strconv.FormatBool(v.b), Len: -1}
	case cfNum:
		return Variable{Name: name, Type: "number", Value: formatNum(v.n), Len: -1}
	case cfStr:
	}

	return Variable{Name: name, Type: "string", Value: QuoteCFML(v.s), Len: -1}
}

// interpolate fills the {expressions} of a log message from the frame. An
// expression that cannot be read shows why, in place, rather than hiding the
// message.
func (s *Session) interpolate(th jdwp.ThreadID, frame int, msg string) string {
	var out strings.Builder

	ev := s.evaluator(th, frame)

	for i := 0; i < len(msg); i++ {
		if msg[i] != '{' {
			out.WriteByte(msg[i])

			continue
		}

		// {{ is a literal {.
		if i+1 < len(msg) && msg[i+1] == '{' {
			out.WriteByte('{')

			i++

			continue
		}

		end := matchBrace(msg, i)
		if end < 0 {
			out.WriteString(msg[i:])

			break
		}

		// Braces that do not hold an expression (JSON-like text, {}) are text.
		if _, err := parseExpr(msg[i+1 : end]); err != nil {
			out.WriteString(msg[i : end+1])
		} else {
			out.WriteString(ev.render(msg[i+1 : end]))
		}

		i = end
	}

	return out.String()
}

// matchBrace returns the index of the } that closes the { at i, or -1.
func matchBrace(s string, i int) int {
	depth, quote := 0, byte(0)

	for j := i; j < len(s); j++ {
		c := s[j]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '{':
			depth++
		case c == '}':
			depth--

			if depth == 0 {
				return j
			}
		}
	}

	return -1
}

// render evaluates one {expression} of a log message as text.
func (ev *evaluator) render(src string) string {
	e, err := parseExpr(src)
	if err != nil {
		return "<" + err.Error() + ">"
	}

	v, err := ev.eval(e)
	if err != nil {
		return "<" + err.Error() + ">"
	}

	return ev.text(v)
}
