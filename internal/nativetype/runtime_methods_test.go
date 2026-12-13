package nativetype

import "testing"

func TestRuntimeMethodChains(t *testing.T) {
	for _, tc := range []struct{ receiver, method, want string }{
		{Java("oracle.sql.TIMESTAMP"), "timestampValue", Type("date")},
		{Java("java.util.concurrent.ConcurrentHashMap"), "keys", Type("enumeration")},
		{Java("java.util.concurrent.ConcurrentHashMap"), "containsKey", Type("boolean")},
		{Type("enumeration"), "hasMoreElements", Type("boolean")},
		{Type("sessionfactory"), "getMetaModel", Type("metamodel")},
		{Type("sessionfactory"), "getAllClassMetadata", Type("map")},
		{Type("metamodel"), "getAllEntityNames", Type("array")},
		{Type("mongodb"), "command", Type("mongo.commandresult")},
		{Type("mongo.commandresult"), "ok", Type("boolean")},
		{Type("map"), "keys", ""},
		{Type("date"), "timestampValue", ""},
		{Type("metamodel"), "getDialect", ""},
		{Type("mongodbcollection"), "mapReduce", ""},
	} {
		if got, ok := Method(tc.receiver, tc.method); got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s.%s got %q (%v), want %q", tc.receiver, tc.method, got, ok, tc.want)
		}
	}
}
