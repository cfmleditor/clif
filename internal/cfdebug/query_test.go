package cfdebug

import (
	"strings"
	"testing"
)

// A query is read as CFML reads it (#847), in ColdFusion 10's class, which
// keeps its rows in rowVector, as in the later ones, which keep them in list.
func TestAQueryIsReadByNameColumnAndRow(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 17, "")
	h.waitStop()

	for _, q := range []string{"request.q", "request.q10"} {
		for expr, want := range map[string]string{
			".recordCount": "3", ".RECORDCOUNT + 1": "4", ".columnList": `"id,name,tags"`, ".currentRow": "1",
			".id": "7", ".name": `"Ada"`, ".id[2]": "8", `["Name"][3]`: `"Cy"`, `.name["2"]`: `"Bob"`,
			".name[1 + 1]": `"Bob"`, ".id[" + q + ".recordCount]": "9", ".tags[1][2]": `"y"`, ".tags[3].k": `"v"`,
			".row_count": "3", ".recordCount gt 2": "true", ".id[2] eq 8 and 1 eq 1": "true",
		} {
			if got := h.eval(q + expr); got != want {
				t.Errorf("%s%s = %s, want %s", q, expr, got, want)
			}
		}

		for expr, want := range map[string]string{
			".nope": "no column nope (it has id, name, tags)", ".id[4]": "no row 4 (it has 3)", ".id[0]": "no row 0",
			"[1]": "by column, then row",
		} {
			if v, err := h.s.Evaluate(0, 0, q+expr); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s%s = %v, %v; want an error with %q", q, expr, v, err, want)
			}
		}

		if got := h.eval(`isDefined("`+q+`.name")`) + h.eval(`isDefined("`+q+`.nope")`); got != "truefalse" {
			t.Errorf("isDefined on %s = %s", q, got)
		}

		v, err := h.s.Evaluate(0, 0, q)
		if err != nil || v.Type != "query" || v.Value != "query [3 rows: id, name, tags]" {
			t.Fatalf("%s = %+v, %v", q, v, err)
		}

		rows, err := h.s.Children(0, v.Ref, 0)
		if err != nil || len(rows) != 3 || !strings.HasPrefix(rows[0].Value, `{id=7, name="Ada", tags=`) {
			t.Errorf("%s rows = %+v, %v", q, rows, err)
		}

		// The first row's cell is an array: it must not be what is set.
		if err := h.s.SetValue(0, 0, q+".tags[1]", "1"); err == nil || !strings.Contains(err.Error(), "not set") {
			t.Errorf("setting a cell of %s: %v", q, err)
		}
	}

	if got := h.eval("request.looped.currentRow") + h.eval("request.looped.name"); got != `2"Bob"` {
		t.Errorf("in a loop on row 2: %s", got)
	}
}

func TestAConditionReadsAQuery(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 17, "request.q10.recordCount gt 3")
	h.breakAt("index.cfm", 18, `request.q10.recordCount gt 2 and request.q10.name[2] eq "bob"`)

	wantAt(t, h.waitStop(), "index.cfm", 18)
}
