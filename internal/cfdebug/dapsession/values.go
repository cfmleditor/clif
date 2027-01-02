package dapsession

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

type dapVariable struct {
	Name               string `json:"name"`
	Value              string `json:"value"`
	Type               string `json:"type"`
	VariablesReference uint64 `json:"variablesReference"`
	Named              int    `json:"namedVariables"`
	Indexed            int    `json:"indexedVariables"`
}

func toVariable(v *dapVariable) cfdebug.Variable {
	out := cfdebug.Variable{Name: v.Name, Value: v.Value, Type: v.Type, Ref: v.VariablesReference, Len: -1}
	if v.Named+v.Indexed > 0 {
		out.Len = v.Named + v.Indexed
	}

	return out
}

// Scope reads a scope of a frame by name, ignoring case.
func (s *Session) Scope(t cfdebug.ThreadID, frame int, name string) (cfdebug.Variable, error) {
	t, err := s.thread(t)
	if err != nil {
		return cfdebug.Variable{}, err
	}

	id, err := s.frameID(t, frame)
	if err != nil {
		return cfdebug.Variable{}, err
	}

	var out struct {
		Scopes []struct {
			Name               string `json:"name"`
			VariablesReference uint64 `json:"variablesReference"`
		} `json:"scopes"`
	}

	if err := s.call(context.Background(), "scopes", map[string]any{"frameId": id}, &out); err != nil {
		return cfdebug.Variable{}, err
	}

	for _, sc := range out.Scopes {
		if strings.EqualFold(sc.Name, name) {
			return cfdebug.Variable{Name: strings.ToUpper(name), Value: "scope", Type: "struct", Ref: sc.VariablesReference, Len: -1}, nil
		}
	}

	return cfdebug.Variable{}, fmt.Errorf("scope %s is not available in this frame", name)
}

// Children lists what a variable holds.
func (s *Session) Children(_ cfdebug.ThreadID, ref uint64, limit int) ([]cfdebug.Variable, error) {
	args := map[string]any{"variablesReference": ref}
	if limit > 0 {
		args["count"] = limit
	}

	var out struct {
		Variables []dapVariable `json:"variables"`
	}

	if err := s.call(context.Background(), "variables", args, &out); err != nil {
		return nil, err
	}

	vs := make([]cfdebug.Variable, len(out.Variables))
	for i := range out.Variables {
		vs[i] = toVariable(&out.Variables[i])
	}

	return vs, nil
}

// Evaluate evaluates an expression in a frame: the adapter's own evaluator,
// which for a CFML engine's debugger takes CFML expressions.
func (s *Session) Evaluate(t cfdebug.ThreadID, frame int, expr string) (cfdebug.Variable, error) {
	t, err := s.thread(t)
	if err != nil {
		return cfdebug.Variable{}, err
	}

	id, err := s.frameID(t, frame)
	if err != nil {
		return cfdebug.Variable{}, err
	}

	var out struct {
		Result             string `json:"result"`
		Type               string `json:"type"`
		VariablesReference uint64 `json:"variablesReference"`
	}

	req := map[string]any{"expression": expr, "frameId": id, "context": "repl"}

	if err := s.call(context.Background(), "evaluate", req, &out); err != nil {
		return cfdebug.Variable{}, err
	}

	return cfdebug.Variable{Name: expr, Value: out.Result, Type: out.Type, Ref: out.VariablesReference, Len: -1}, nil
}

// SetValue assigns to a variable: it walks the path to the container
// (`variables.user`) and sets the last name in it with setVariable.
func (s *Session) SetValue(t cfdebug.ThreadID, frame int, expr, value string) error {
	t, err := s.thread(t)
	if err != nil {
		return err
	}

	segs := splitPath(expr)
	if len(segs) == 0 {
		return errors.New("nothing to set")
	}

	if len(segs) == 1 && cfdebug.IsScope(segs[0]) {
		return fmt.Errorf("cannot assign to scope %s", segs[0])
	}

	var cont cfdebug.Variable

	switch {
	case cfdebug.IsScope(segs[0]) && len(segs) > 1:
		if cont, err = s.Scope(t, frame, segs[0]); err != nil {
			return err
		}

		segs = segs[1:]
	default:
		if cont, err = s.unscoped(t, frame, segs[0]); err != nil {
			return err
		}
	}

	for _, seg := range segs[:len(segs)-1] {
		if cont.Ref == 0 {
			return fmt.Errorf("cannot set %s here", expr)
		}

		kids, err := s.Children(t, cont.Ref, 0)
		if err != nil {
			return err
		}

		next := findChild(kids, seg)
		if next == nil || next.Ref == 0 {
			return fmt.Errorf("%s is not a struct or array here", seg)
		}

		cont = *next
	}

	if cont.Ref == 0 {
		return fmt.Errorf("cannot set %s here", expr)
	}

	return s.call(context.Background(), "setVariable", map[string]any{
		"variablesReference": cont.Ref, "name": segs[len(segs)-1], "value": cfmlLiteral(value),
	}, nil)
}

// unscoped finds the scope an unscoped name is set in: the function's local or
// arguments scope when that has it, as in CFML, else VARIABLES.
func (s *Session) unscoped(t cfdebug.ThreadID, frame int, name string) (cfdebug.Variable, error) {
	for _, scope := range []string{"local", "arguments"} {
		sc, err := s.Scope(t, frame, scope)
		if err != nil || sc.Ref == 0 {
			continue
		}

		if kids, err := s.Children(t, sc.Ref, 0); err == nil && findChild(kids, name) != nil {
			return sc, nil
		}
	}

	return s.Scope(t, frame, "variables")
}

// cfmlLiteral makes a typed value something Lucee's debugger can assign: it
// evaluates the value as a CFML expression, where the prompt's "set x = hello"
// means the string hello. A number, a boolean or a quoted string is left alone.
func cfmlLiteral(v string) string {
	v = strings.TrimSpace(v)

	if isCFMLNumber(v) {
		return v
	}

	switch strings.ToLower(v) {
	case "true", "false", "null":
		return v
	}

	if n := len(v); n >= 2 && (v[0] == '"' && v[n-1] == '"' || v[0] == '\'' && v[n-1] == '\'') {
		return v
	}

	return `"` + strings.NewReplacer(`"`, `""`, `#`, `##`).Replace(v) + `"`
}

func isCFMLNumber(v string) bool {
	if v == "" || strings.ContainsAny(v, "_xXbBoO") {
		return false
	}

	f, err := strconv.ParseFloat(v, 64)

	return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func findChild(kids []cfdebug.Variable, name string) *cfdebug.Variable {
	for i := range kids {
		if strings.EqualFold(kids[i].Name, name) {
			return &kids[i]
		}
	}

	return nil
}

// splitPath splits `a.b[1].c` into a, b, [1], c, and `form["first-name"]` into
// form, first-name.
func splitPath(expr string) []string {
	var segs []string

	var cur strings.Builder

	flush := func() {
		if cur.Len() > 0 {
			segs = append(segs, cur.String())
			cur.Reset()
		}
	}

	expr = strings.TrimSpace(expr)

	for i := 0; i < len(expr); i++ {
		if key, end, ok := quotedKey(expr, i); ok {
			flush()

			segs, i = append(segs, key), end

			continue
		}

		switch c := expr[i]; c {
		case '.':
			flush()
		case '[':
			flush()
			cur.WriteByte(c)
		default:
			cur.WriteByte(c)
		}
	}

	flush()

	return segs
}

// quotedKey reads a ["key"] that starts at i: the key, with a doubled quote as
// one, and where its ] is.
func quotedKey(expr string, i int) (key string, end int, ok bool) {
	if expr[i] != '[' {
		return "", 0, false
	}

	rest := strings.TrimLeft(expr[i+1:], " \t")
	if rest == "" || rest[0] != '"' && rest[0] != '\'' {
		return "", 0, false
	}

	var b strings.Builder

	for j := 1; j < len(rest); j++ {
		if rest[j] != rest[0] {
			b.WriteByte(rest[j])

			continue
		}

		if j+1 < len(rest) && rest[j+1] == rest[0] {
			b.WriteByte(rest[0])

			j++

			continue
		}

		after := strings.TrimLeft(rest[j+1:], " \t")
		if !strings.HasPrefix(after, "]") {
			return "", 0, false
		}

		return b.String(), len(expr) - len(after), true
	}

	return "", 0, false
}

const (
	maxDumpDepth = 8
	maxDumpNodes = 2000
)

// Dump renders a variable and, to depth levels, what it holds.
func (s *Session) Dump(t cfdebug.ThreadID, v *cfdebug.Variable, depth int) (string, error) {
	if v == nil {
		return "", nil
	}

	depth = min(depth, maxDumpDepth)

	var b strings.Builder

	budget := maxDumpNodes

	s.dump(&b, t, v, depth, "", map[uint64]bool{}, &budget)

	return b.String(), nil
}

func (s *Session) dump(b *strings.Builder, t cfdebug.ThreadID, v *cfdebug.Variable, depth int, indent string, seen map[uint64]bool, budget *int) {
	if *budget <= 0 {
		fmt.Fprintf(b, "%s… <truncated>\n", indent)

		return
	}

	*budget--

	if v.Ref == 0 || depth <= 0 {
		fmt.Fprintf(b, "%s%s = %s\n", indent, v.Name, v.Value)

		return
	}

	if seen[v.Ref] {
		fmt.Fprintf(b, "%s%s = %s <cycle>\n", indent, v.Name, v.Value)

		return
	}

	seen[v.Ref] = true

	defer delete(seen, v.Ref)

	fmt.Fprintf(b, "%s%s = %s\n", indent, v.Name, v.Value)

	kids, err := s.Children(t, v.Ref, 0)
	if err != nil {
		fmt.Fprintf(b, "%s  <%v>\n", indent, err)

		return
	}

	for i := range kids {
		if *budget <= 0 {
			fmt.Fprintf(b, "%s  … <truncated>\n", indent)

			return
		}

		s.dump(b, t, &kids[i], depth-1, indent+"  ", seen, budget)
	}
}
