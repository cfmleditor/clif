package dapsession

import (
	"context"
	"errors"
	"fmt"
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

	var cont cfdebug.Variable

	switch {
	case cfdebug.IsScope(segs[0]) && len(segs) > 1:
		if cont, err = s.Scope(t, frame, segs[0]); err != nil {
			return err
		}

		segs = segs[1:]
	default:
		// An unscoped name is set in VARIABLES, as CFML does.
		if cont, err = s.Scope(t, frame, "variables"); err != nil {
			return err
		}
	}

	for _, seg := range segs[:len(segs)-1] {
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

	return s.call(context.Background(), "setVariable", map[string]any{
		"variablesReference": cont.Ref, "name": segs[len(segs)-1], "value": cfmlLiteral(value),
	}, nil)
}

// cfmlLiteral makes a typed value something Lucee's debugger can assign: it
// evaluates the value as a CFML expression, where the prompt's "set x = hello"
// means the string hello. A number, a boolean or a quoted string is left alone.
func cfmlLiteral(v string) string {
	v = strings.TrimSpace(v)

	if _, err := strconv.ParseFloat(v, 64); err == nil {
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

func findChild(kids []cfdebug.Variable, name string) *cfdebug.Variable {
	for i := range kids {
		if strings.EqualFold(kids[i].Name, name) {
			return &kids[i]
		}
	}

	return nil
}

// splitPath splits `a.b[1].c` into a, b, [1], c.
func splitPath(expr string) []string {
	var segs []string

	var cur strings.Builder

	flush := func() {
		if cur.Len() > 0 {
			segs = append(segs, cur.String())
			cur.Reset()
		}
	}

	for _, r := range strings.TrimSpace(expr) {
		switch r {
		case '.':
			flush()
		case '[':
			flush()
			cur.WriteRune(r)
		default:
			cur.WriteRune(r)
		}
	}

	flush()

	return segs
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
