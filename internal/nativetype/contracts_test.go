package nativetype

import "testing"

func TestNativeContractsPreserveDifferentResultTypes(t *testing.T) {
	for _, tc := range []struct{ family, method, result string }{
		{"iterator", "next", "$any"},
		{"resultset", "next", Type("boolean")},
		{"map", "entrySet", Type("set.entry")},
		{"iterator.entry", "next", Type("entry")},
		{"hibernatesession", "getStatistics", Type("sessionstatistics")},
		{"sessionfactory", "getStatistics", Type("statistics")},
		{"object", "toString", Type("string")},
		{"duration", "dividedBy", "$any"},
		{"duration", "of", Type("duration")},
		{"duration", "addTo", "$any"},
		{"duration", "subtractFrom", "$any"},
		{"localdatetime", "plusNanos", Type("localdatetime")},
		{"localdatetime", "minusNanos", Type("localdatetime")},
		{"pool", "getLastBorrowed", Type("numeric")},
		{"pool", "setLastBorrowed", Type("void")},
		{"pool", "setMinEvictableIdleTimeMillis", Type("void")},
		{"pool", "getMaxTotal", Type("numeric")},
		{"pool", "getJmxName", "$any"},
		{"array", "addAll", Type("boolean")},
		{"array", "add", "$any"},
		{"array", "get", "$any"},
		{"array", "remove", "$any"},
		{"array", "size", Type("numeric")},
		{"array", "iterator", Type("iterator")},
		{"array", "containsAll", Type("boolean")},
		{"array", "removeAll", Type("boolean")},
		{"array", "retainAll", Type("boolean")},
		{"array", "toJson", Type("string")},
		{"query", "valueList", Type("string")},
		{"query", "toJson", Type("string")},
		{"query", "duplicate", Type("query")},
		{"string", "hash", Type("string")},
		{"string", "stringLen", Type("numeric")},
		{"string", "listGetDuplicates", Type("string")},
		{"string", "listMap", Type("string")},
		{"string", "listFilter", Type("string")},
		{"string", "map", Type("string")},
		{"string", "filter", Type("string")},
		{"string", "listSome", Type("boolean")},
		{"string", "listEvery", Type("boolean")},
		{"string", "some", Type("boolean")},
		{"string", "every", Type("boolean")},
		{"string", "each", Type("void")},
		{"string", "listEach", Type("void")},
		{"struct", "toSorted", Type("struct")},
		{"struct", "toJson", Type("string")},
		{"query", "columnData", Type("array")},
		{"query", "some", Type("boolean")},
		{"query", "every", Type("boolean")},
		{"query", "reduce", "$any"},
		{"string", "reduce", "$any"},
		{"string", "deserializeJSON", "$any"},
		{"string", "listReduce", "$any"},
		{"struct", "containsValue", Type("boolean")},
		{"struct", "keySet", Type("set")},
		{"mongodbcollection", "stats", Type("struct")},
		{"mongodbcollection", "storageSize", Type("numeric")},
		{"mongodbcollection", "totalIndexSize", Type("numeric")},
		{"mongodbcollection", "getIndexInfo", Type("array")},
		{"mongodbcollection", "rename", Type("void")},
		{"mongodbcollection", "createSearchIndex", Type("string")},
		{"processbuilder", "redirectErrorStream", Type("processbuilder")},
		{"processbuilder", "environment", Type("map")},
		{"processbuilder", "start", Type("process")},
		{"process", "waitFor", Type("numeric")},
		{"process", "isAlive", Type("boolean")},
		{"process", "getInputStream", Type("inputstream")},
		{"inputstream", "available", Type("numeric")},
		{"inputstream", "readNBytes", "$any"},
		{"catchblock", "getPageException", Type("throwable")},
		{"catchblock", "keyExists", Type("boolean")},
		{"throwable", "getCause", Type("throwable")},
		{"throwable", "getClass", Type("class")},
		{"lucee.extensionmetadata", "_getVersion", Type("string")},
		{"lucee.extensionmetadata", "getBundles", "$any"},
	} {
		got, ok := Method(Type(tc.family), tc.method)
		if !ok || got != tc.result {
			t.Errorf("%s.%s = %q,%v; want %q", tc.family, tc.method, got, ok, tc.result)
		}
	}

	for _, tc := range []struct{ family, method string }{
		{"mongodbcollection", "mapReduce"},
		{"object", "clone"},
		{"map", "clone"},
		{"object", "finalize"},
		{"instant", "getDayOfWeek"},
		{"localtime", "plusWeeks"},
		{"sessionstatistics", "setStatisticsEnabled"},
	} {
		if _, ok := Method(Type(tc.family), tc.method); ok {
			t.Errorf("invalid public contract %s.%s", tc.family, tc.method)
		}
	}
}

func TestNativeGuessRequiresOneCompleteFamily(t *testing.T) {
	if got := Guess([]string{"entrySet", "containsKey"}); got != Type("map") {
		t.Fatal(got)
	}

	for _, observed := range [][]string{nil, {"toString"}, {"next"}, {"entrySet", "absent"}} {
		if got := Guess(observed); got != "" {
			t.Fatalf("%v unexpectedly selected %s", observed, got)
		}
	}

	if got := EngineProducer("getPageContext", "generic"); got != "" {
		t.Fatal(got)
	}

	if got := EngineProducer("getPageContext", "lucee"); got != Type("lucee.pagecontext") {
		t.Fatal(got)
	}
}

func TestNativeGuessFallsBackToPrimitiveFamilies(t *testing.T) {
	for _, tc := range []struct {
		name    string
		methods []string
		want    string
	}{
		{"string", []string{"strip", "listToArray"}, Type("string")},
		{"array", []string{"resize", "indexExists"}, Type("array")},
		{"struct", []string{"isOrdered", "keyArray"}, Type("struct")},
		{"builder", []string{"ensureCapacity", "setLength"}, Type("stringbuilder")},
		{"existing family priority", []string{"indexOf", "length"}, Type("list")},
		{"query-only API", []string{"columnData", "reduce"}, Type("query")},
		{"ambiguous query reducer", []string{"reduce"}, ""},
		{"ambiguous query predicate", []string{"some"}, ""},
		{"ambiguous query every", []string{"every"}, ""},
		{"ambiguous query transform", []string{"filter", "map"}, ""},
		{"ambiguous primitive get", []string{"get"}, ""},
		{"ambiguous primitive", []string{"reverse"}, ""},
		{"mixed incompatible methods", []string{"strip", "resize"}, ""},
		{"unsupported method", []string{"ensureCapacity", "absent"}, ""},
		{"generic object", []string{"toString", "getClass"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Guess(tc.methods); got != tc.want {
				t.Fatalf("Guess(%v) = %q; want %q", tc.methods, got, tc.want)
			}
		})
	}
}

// TestHibernateContractsCoverWhatORMCodeCalls: cborm and the applications
// built on it call Session.beginTransaction()/createCriteria(), Lucee's
// getActualSession(), and ClassMetadata.getIdentifierType()/getPropertyType()/
// hasIdentifierProperty()/getTableName(). Missing from the contracts, each was
// reported as a method the object lacks, where v0.5.2 accepted them.
func TestHibernateContractsCoverWhatORMCodeCalls(t *testing.T) {
	for _, tc := range []struct{ typ, method, want string }{
		{"hibernatesession", "beginTransaction", "$any"},
		{"hibernatesession", "createCriteria", "$any"},
		{"hibernatesession", "getActualSession", "$any"},
		{"classmetadata", "getIdentifierType", "$any"},
		{"classmetadata", "getPropertyType", "$any"},
		{"classmetadata", "hasIdentifierProperty", Type("boolean")},
		{"classmetadata", "getTableName", Type("string")},
	} {
		if got, ok := Method(Type(tc.typ), tc.method); !ok || got != tc.want {
			t.Errorf("%s.%s = %q, %v; want %q", tc.typ, tc.method, got, ok, tc.want)
		}
	}
}

// TestNumericContractsCoverMemberFunctionSyntax: Lucee (and CF2016+) support
// member-function syntax on primitive numeric receivers — the lucee corpus
// test functions call a.sgn(), y.abs(), a.aCos(), and similar directly on
// numbers — natives were declared without members, and each call was
// reported as "not found on builtin native.numeric".
func TestNumericContractsCoverMemberFunctionSyntax(t *testing.T) {
	numeric := []string{"abs", "aCos", "aSin", "atn", "bitAnd", "bitMaskClear", "bitMaskRead", "bitMaskSet", "bitNot", "bitOr", "bitSHLN", "bitSHRN", "bitXor", "ceiling", "cos", "fix", "floor", "int", "len", "log", "log10", "max", "min", "round", "sgn", "sin", "sqr", "tan"}
	for _, name := range numeric {
		if got, ok := Method(Type("numeric"), name); !ok || got != Type("numeric") {
			t.Errorf("numeric.%s = %q, %v; want %q", name, got, ok, Type("numeric"))
		}
	}

	for _, name := range []string{"booleanFormat", "formatBaseN"} {
		if got, ok := Method(Type("numeric"), name); !ok || got != Type("string") {
			t.Errorf("numeric.%s = %q, %v; want %q", name, got, ok, Type("string"))
		}
	}

	for _, name := range []string{"nope", "reReplace", "append"} {
		if _, ok := Method(Type("numeric"), name); ok {
			t.Errorf("numeric.%s unexpectedly supported", name)
		}
	}
}

// Members of Lucee's PageContext and configuration interfaces that no contract
// types are accepted with an erased result; typed ones keep their type, and a
// name the interfaces do not declare is still not a method.
func TestLuceeAPIMembersAreAcceptedAndKeepTheirTypes(t *testing.T) {
	for _, tc := range []struct{ component, method, want string }{
		{"lucee.pagecontext", "getId", "$any"},
		{"lucee.pagecontext", "getCFID", "$any"},
		{"lucee.pagecontext", "getConfig", Type("lucee.config")},
		{"lucee.config", "getMavenDir", "$any"},
		{"lucee.config", "getApplicationPageSource", "$any"},
		{"lucee.config", "getJDBCDriverById", Type("lucee.jdbcdriver")},
	} {
		if got, ok := Method(Type(tc.component), tc.method); !ok || got != tc.want {
			t.Errorf("%s.%s = %q, %v; want %q", tc.component, tc.method, got, ok, tc.want)
		}
	}

	for _, tc := range []struct{ component, method string }{
		{"lucee.pagecontext", "notAMethodOfPageContext"},
		{"lucee.config", "notAMethodOfConfig"},
	} {
		if got, ok := Method(Type(tc.component), tc.method); ok {
			t.Errorf("%s.%s was accepted as %q", tc.component, tc.method, got)
		}
	}
}

func TestAQueryAcceptsItsJavaMethods(t *testing.T) {
	for _, m := range []string{"getName", "getSql", "go", "getColumnCount", "getMeta"} {
		if _, ok := Method(Type("query"), m); !ok {
			t.Errorf("query.%s not accepted", m)
		}
	}

	if r, _ := Method(Type("query"), "getRecordCount"); r != Type("numeric") {
		t.Errorf("getRecordCount lost its type: %q", r)
	}
}

func TestMoreBuiltinResultsAreTyped(t *testing.T) {
	for name, want := range map[string]string{
		"getCanonicalPath": Type("string"), "structKeyList": Type("string"), "sanitizeHtml": Type("string"),
		"lsNumberFormat": Type("string"), "createTime": Type("date"), "extensionList": Type("query"),
		"querySlice": Type("query"), "getComponentMetadata": Type("struct"),
	} {
		if got := Producer(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestGetTimeZoneIsAJavaTimeZone(t *testing.T) {
	if Producer("getTimeZone") != Type("timezone") {
		t.Fatal("getTimeZone is not a timezone")
	}

	if r, ok := Method(Type("timezone"), "getDefault"); !ok || r != Type("timezone") {
		t.Errorf("getDefault: %q %v", r, ok)
	}

	if _, ok := Method(Type("timezone"), "notAMethod"); ok {
		t.Error("an unknown TimeZone method was accepted")
	}
}

func TestJavaTimeZonedMembersAreAccepted(t *testing.T) {
	for _, tc := range [][2]string{{"zoneddatetime", "getYear"}, {"zoneddatetime", "getMonthValue"}, {"zoneddatetime", "minusDays"}} {
		if _, ok := Method(Type(tc[0]), tc[1]); !ok {
			t.Errorf("%s.%s not accepted", tc[0], tc[1])
		}
	}
}

func TestJDKMembersOfDurationDateClassAndArrayAreAccepted(t *testing.T) {
	for _, tc := range [][2]string{{"duration", "toDaysPart"}, {"date", "setMinutes"}, {"date", "clone"}, {"class", "getDeclaredField"}, {"array", "clone"}, {"list", "clone"}} {
		if _, ok := Method(Type(tc[0]), tc[1]); !ok {
			t.Errorf("%s.%s not accepted", tc[0], tc[1])
		}
	}

	if r, _ := Method(Type("class"), "getName"); r != Type("string") {
		t.Errorf("getName lost its type: %q", r)
	}
}

func TestLuceeFactoryAndServletMembersAreAccepted(t *testing.T) {
	for _, tc := range [][2]string{{"lucee.pagecontext", "getServlet"}, {"lucee.pagecontext", "hasCFSession"}, {"lucee.config", "getConfigServerImpl"}, {"lucee.factory", "getServlet"}} {
		if _, ok := Method(Type(tc[0]), tc[1]); !ok {
			t.Errorf("%s.%s not accepted", tc[0], tc[1])
		}
	}
}

func TestOffsetDateTimeMembersAreAccepted(t *testing.T) {
	cases := []struct {
		method string
		want   string
	}{
		{"getYear", Type("numeric")},
		{"getMonthValue", Type("numeric")},
		{"getDayOfMonth", Type("numeric")},
		{"getHour", Type("numeric")},
		{"toEpochSecond", Type("numeric")},
		{"getMonth", Type("enum")},
		{"toLocalDate", Type("localdate")},
		{"toLocalTime", Type("localtime")},
		{"getOffset", Type("zoneid")},
		{"atZoneSameInstant", Type("zoneddatetime")},
		{"minusDays", Type("offsetdatetime")},
		{"withOffsetSameLocal", Type("offsetdatetime")},
		{"truncatedTo", Type("offsetdatetime")},
	}

	for _, tc := range cases {
		got, ok := Method(Type("offsetdatetime"), tc.method)
		if !ok || got != tc.want {
			t.Errorf("offsetdatetime.%s = (%q, %v), want (%q, true)", tc.method, got, ok, tc.want)
		}
	}

	temporalCases := []struct {
		family string
		method string
		want   string
	}{
		{"localdate", "isLeapYear", Type("boolean")},
		{"localdate", "lengthOfMonth", Type("numeric")},
		{"localdate", "getMonth", Type("enum")},
		{"localdatetime", "getMonth", Type("enum")},
		{"localtime", "toSecondOfDay", Type("numeric")},
		{"localtime", "truncatedTo", Type("localtime")},
		{"zoneddatetime", "truncatedTo", Type("zoneddatetime")},
		{"instant", "plusNanos", Type("instant")},
	}

	for _, tc := range temporalCases {
		got, ok := Method(Type(tc.family), tc.method)
		if !ok || got != tc.want {
			t.Errorf("%s.%s = (%q, %v), want (%q, true)", tc.family, tc.method, got, ok, tc.want)
		}
	}
}
