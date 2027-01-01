package cfdebug

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/jdwp"
)

// A ColdFusion query (coldfusion.sql.QueryTable) keeps its column names in
// col_names and its rows in list (rowVector in ColdFusion 10), each row
// holding its cells in rowData in column order. Read that way a query is a
// table, not a pile of Java fields.

// queryRowFields are the fields that hold a query's rows.
var queryRowFields = [...]string{"list", "rowVector"}

// isQuery reports whether a class is a ColdFusion query.
func (s *Session) isQuery(ci *classInfo) bool {
	return s.findField(ci, "col_names") != nil &&
		(s.findField(ci, queryRowFields[0]) != nil || s.findField(ci, queryRowFields[1]) != nil)
}

// holdsQuery reports whether v is a ColdFusion query.
func (s *Session) holdsQuery(v jdwp.Value) bool {
	if v.IsNull() || !v.IsObject() || v.Tag == jdwp.TagString {
		return false
	}

	rt, err := s.conn.ObjectType(v.Obj)
	if err != nil {
		return false
	}

	ci := s.class(rt, "")

	return s.kindOf(ci) == kindObject && s.isQuery(ci)
}

// queryRows returns the list holding a query's rows.
func (s *Session) queryRows(obj jdwp.ObjectID) (jdwp.Value, bool) {
	for _, name := range queryRowFields {
		if l, ok := s.objectField(obj, name); ok {
			return l, true
		}
	}

	return jdwp.Value{}, false
}

// queryMember reads what the first of segs, or the first two, name in a
// query: recordCount, columnList or currentRow; a column, `q.name[2]` its
// second row and `q.name` the current one; or a Java field. It returns how
// many segments it used.
func (s *Session) queryMember(th jdwp.ThreadID, q jdwp.Value, segs []segment) (jdwp.Value, int, error) {
	seg := segs[0]
	if seg.isIndex {
		return jdwp.Value{}, 0, fmt.Errorf("a query is read by column, then row: q.column[%d]", seg.index)
	}

	switch strings.ToLower(seg.name) {
	case "recordcount":
		n, err := s.queryLen(th, q.Obj)

		return jdwp.IntValue(conv.Int32(n)), 1, err
	case "currentrow":
		n, err := s.queryRow(th, q.Obj)

		return jdwp.IntValue(conv.Int32(n)), 1, err
	}

	cols := s.queryColumns(th, q.Obj)

	if strings.EqualFold(seg.name, "columnlist") {
		v, err := s.newString(th, strings.Join(cols, ","))

		return v, 1, err
	}

	col := slices.IndexFunc(cols, func(c string) bool { return strings.EqualFold(c, seg.name) })
	if col < 0 {
		if v, err := s.member(th, q, seg); err == nil {
			return v, 1, nil
		}

		return jdwp.Value{}, 0, &missingError{fmt.Sprintf("the query has no column %s (it has %s)", seg.name, strings.Join(cols, ", "))}
	}

	row, used, indexed := 0, 1, false
	if len(segs) > 1 {
		row, indexed = rowIndex(segs[1])
	}

	if indexed {
		used = 2
	} else {
		var err error
		if row, err = s.queryRow(th, q.Obj); err != nil {
			return jdwp.Value{}, 0, err
		}
	}

	v, err := s.queryCell(th, q.Obj, row, col)

	return v, used, err
}

// rowIndex is the row seg names: `[2]`, or `["2"]`, as a loop's index can be.
func rowIndex(seg segment) (int, bool) {
	if seg.isIndex {
		return seg.index, true
	}

	n, err := strconv.Atoi(seg.name)

	return n, err == nil && seg.quoted
}

// queryLen counts a query's rows.
func (s *Session) queryLen(th jdwp.ThreadID, obj jdwp.ObjectID) (int, error) {
	n := 0

	if rows, ok := s.queryRows(obj); ok {
		n = s.size(th, rows.Obj)
	}

	if n < 0 {
		return 0, errors.New("the query's rows cannot be counted")
	}

	return n, nil
}

// queryRow is the row a loop over the query is on, or 1 outside one, as CFML
// has it. The query is a java.sql.ResultSet, whose getRow is 0 there.
func (s *Session) queryRow(th jdwp.ThreadID, obj jdwp.ObjectID) (int, error) {
	r, err := s.invoke(th, obj, "getRow", "()I")
	if err != nil {
		return 0, fmt.Errorf("the query's current row cannot be read, so name one, as q.column[1]: %w", err)
	}

	n, _ := r.Int32()

	return max(int(n), 1), nil
}

// queryCell reads one cell of a query: row counts from 1, col from 0.
func (s *Session) queryCell(th jdwp.ThreadID, obj jdwp.ObjectID, row, col int) (jdwp.Value, error) {
	n, err := s.queryLen(th, obj)
	if err != nil {
		return jdwp.Value{}, err
	}

	if row < 1 || row > n {
		return jdwp.Value{}, &missingError{fmt.Sprintf("the query has no row %d (it has %d)", row, n)}
	}

	rows, _ := s.queryRows(obj)

	r, err := s.invoke(th, rows.Obj, "get", "(I)", jdwp.IntValue(conv.Int32(row-1)))
	if err != nil {
		return jdwp.Value{}, err
	}

	if !r.IsNull() {
		if data, ok := s.objectField(r.Obj, "rowData"); ok {
			return s.indexArray(data.Obj, segment{index: col + 1, isIndex: true})
		}
	}

	return jdwp.Value{}, fmt.Errorf("row %d of the query cannot be read", row)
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
	rows, _ := s.queryLen(th, obj)

	out.Type, out.Len, out.Ref = "query", rows, uint64(obj)
	out.Value = fmt.Sprintf("query [%d rows: %s]", rows, strings.Join(cols, ", "))
}

// queryChildren lists a query's rows as `[n] = {col=value, ...}`.
func (s *Session) queryChildren(th jdwp.ThreadID, obj jdwp.ObjectID, limit int) ([]Variable, error) {
	l, ok := s.queryRows(obj)
	if !ok {
		return nil, nil
	}

	n := s.size(th, l.Obj)
	if n <= 0 {
		return nil, nil
	}

	cols := s.queryColumns(th, obj)
	count := min(n, limit)
	out := make([]Variable, 0, count)

	for i := range count {
		row, err := s.invoke(th, l.Obj, "get", "(I)", jdwp.IntValue(conv.Int32(i)))
		if err != nil {
			return nil, err
		}

		v := Variable{Name: fmt.Sprintf("[%d]", i+1), Type: "struct", Len: len(cols)}

		if !row.IsNull() && row.IsObject() {
			if data, ok := s.objectField(row.Obj, "rowData"); ok {
				cells, _ := s.arrayChildren(th, data.Obj, len(cols))

				parts := make([]string, 0, len(cols))
				for j, c := range cols {
					if j < len(cells) {
						parts = append(parts, c+"="+cells[j].Value)
					}
				}

				v.Value = "{" + strings.Join(parts, ", ") + "}"
			}
		}

		out = append(out, v)
	}

	return out, nil
}
