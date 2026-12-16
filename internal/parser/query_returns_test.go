package parser

import (
	"slices"
	"testing"
)

func TestReturnedQueryColumns(t *testing.T) {
	cases := []struct {
		name string
		src  string
		fn   string
		want []string
		ok   bool
	}{
		{
			name: "script direct queryExecute",
			src:  `component { function getUsers() { return queryExecute("SELECT id, email AS user_email FROM users"); } }`,
			fn:   "getUsers",
			want: []string{"id", "user_email"},
			ok:   true,
		},
		{
			name: "script direct queryNew",
			src:  `component { function emptyRows() { return queryNew("template,templateId,parentId"); } }`,
			fn:   "emptyRows",
			want: []string{"template", "templateId", "parentId"},
			ok:   true,
		},
		{
			name: "script local var query",
			src:  "component {\nfunction listOrders() {\n var q = queryExecute(\"SELECT order_id, total FROM orders\");\n return q;\n}\n}",
			fn:   "listOrders",
			want: []string{"order_id", "total"},
			ok:   true,
		},
		{
			name: "tag cfquery and cfreturn",
			src:  "<cfcomponent>\n<cffunction name=\"getItems\">\n<cfquery name=\"local.q\">\nSELECT sku, price FROM items\n</cfquery>\n<cfreturn local.q>\n</cffunction>\n</cfcomponent>",
			fn:   "getItems",
			want: []string{"sku", "price"},
			ok:   true,
		},
		{
			name: "select star returns unknown",
			src:  `component { function allUsers() { return queryExecute("SELECT * FROM users"); } }`,
			fn:   "allUsers",
			ok:   false,
		},
		{
			name: "disagreeing return branches return unknown",
			src:  "component {\nfunction pick(flag) {\n if (flag) return queryNew(\"a,b\");\n return queryNew(\"c,d\");\n}\n}",
			fn:   "pick",
			ok:   false,
		},
		{
			name: "nested closure return is ignored",
			src:  "component {\nfunction getUsers() {\n var q = queryNew(\"id,name\");\n arr.map(function(x) { return x; });\n return q;\n}\n}",
			fn:   "getUsers",
			want: []string{"id", "name"},
			ok:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ReturnedQueryColumns(tc.src, tc.fn)
			if ok != tc.ok {
				t.Fatalf("ok = %v (cols=%v), want %v", ok, got, tc.ok)
			}

			if tc.ok && !slices.Equal(got, tc.want) {
				t.Errorf("cols = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestQuerySourceCall(t *testing.T) {
	src := "component {\nfunction run() {\n var rows = userService.getUsers(active=true);\n rows.\n}\n}\n"
	before := len(src) - len(" rows.\n}\n}\n")

	recv, method, ok := QuerySourceCall(src, "rows", before, nil)
	if !ok || recv != "userService" || method != "getUsers" {
		t.Fatalf("QuerySourceCall = (%q, %q, %v), want (userService, getUsers, true)", recv, method, ok)
	}

	// Reassignment to non-call clears it.
	reassigned := "component {\nfunction run() {\n var rows = userService.getUsers();\n rows = {};\n rows.\n}\n}\n"
	if r, m, ok := QuerySourceCall(reassigned, "rows", len(reassigned), nil); ok {
		t.Fatalf("expected false after reassignment, got (%q, %q, true)", r, m)
	}
}

func TestQuerySourceCallDoesNotAllocateWithoutAssignment(t *testing.T) {
	// Ordinary component receiver (parameter, never assigned `=`) should hit
	// the zero-allocation fast gate without tokenizing the function.
	src := "component {\nfunction run(userService) {\n userService.find(1);\n userService.save(2);\n userService.\n}\n}\n"
	before := len(src) - len(" userService.\n}\n}\n")

	allocs := testing.AllocsPerRun(20, func() {
		if _, _, ok := QuerySourceCall(src, "userService", before, nil); ok {
			t.Fatal("expected false")
		}
	})
	if allocs != 0 {
		t.Fatalf("QuerySourceCall allocated %.1f times on unassigned receiver, want 0", allocs)
	}
}

func TestQueryExpressionMustEndAtCall(t *testing.T) {
	for _, suffix := range []string{".recordCount", "[1]", ".len()", " + 1"} {
		src := "component { function run(){var total=svc.users(filter(1))" + suffix + "; total."
		if _, _, ok := QuerySourceCall(src, "total", len(src), nil); ok {
			t.Errorf("accepted assignment suffix %s", suffix)
		}

		if _, ok := ReturnedQueryColumns("component { function run(){return queryNew('id')"+suffix+";} }", "run"); ok {
			t.Errorf("accepted return suffix %s", suffix)
		}
	}
}
