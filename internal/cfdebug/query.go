package cfdebug

import (
	"fmt"
	"strings"

	"github.com/cfmleditor/clif/internal/jdwp"
)

// A ColdFusion query (coldfusion.sql.QueryTable) keeps its column names in
// col_names and its rows in list, each row holding its cells in rowData in
// column order. Read that way a query is a table, not a pile of Java fields.

// isQuery reports whether a class is a ColdFusion query.
func (s *Session) isQuery(ci *classInfo) bool {
	return s.findField(ci, "col_names") != nil && s.findField(ci, "list") != nil
}

// queryColumns returns a query's column names.
func (s *Session) queryColumns(th jdwp.ThreadID, obj jdwp.ObjectID) []string {
	arr, ok := s.objectField(obj, "col_names")
	if !ok {
		return nil
	}

	vars, err := s.arrayChildren(th, arr.Obj, maxShown)
	if err != nil {
		return nil
	}

	out := make([]string, 0, len(vars))
	for i := range vars {
		out = append(out, unquoteText(vars[i].Value))
	}

	return out
}

// unquoteText is a string value without the quotes it is shown in.
func unquoteText(shown string) string {
	if len(shown) >= 2 && shown[0] == '"' && shown[len(shown)-1] == '"' {
		return unquoteCFML(shown)
	}

	return shown
}

// describeQuery fills in out for a query.
func (s *Session) describeQuery(th jdwp.ThreadID, out *Variable) {
	obj := out.val.Obj
	cols := s.queryColumns(th, obj)
	rows := 0

	if l, ok := s.objectField(obj, "list"); ok {
		rows = s.size(th, l.Obj)
	}

	out.Type, out.Len, out.Ref = "query", rows, uint64(obj)
	out.Value = fmt.Sprintf("query [%d rows: %s]", rows, strings.Join(cols, ", "))
}

// queryChildren lists a query's rows as `[n] = {col=value, ...}`.
func (s *Session) queryChildren(th jdwp.ThreadID, obj jdwp.ObjectID, limit int) ([]Variable, error) {
	l, ok := s.objectField(obj, "list")
	if !ok {
		return nil, nil
	}

	cols := s.queryColumns(th, obj)

	rows, err := s.invoke(th, l.Obj, "toArray", "()[Ljava/lang/Object;")
	if err != nil {
		return nil, err
	}

	rowObjs, err := s.arrayChildren(th, rows.Obj, limit)
	if err != nil {
		return nil, err
	}

	out := make([]Variable, 0, len(rowObjs))

	for i := range rowObjs {
		v := Variable{Name: rowObjs[i].Name, Type: "struct", Len: len(cols)}

		if data, ok := s.objectField(rowObjs[i].val.Obj, "rowData"); ok {
			cells, _ := s.arrayChildren(th, data.Obj, len(cols))

			parts := make([]string, 0, len(cols))
			for j, c := range cols {
				if j < len(cells) {
					parts = append(parts, c+"="+cells[j].Value)
				}
			}

			v.Value = "{" + strings.Join(parts, ", ") + "}"
		}

		out = append(out, v)
	}

	return out, nil
}
