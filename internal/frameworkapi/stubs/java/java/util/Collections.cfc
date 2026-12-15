// Stub for java.util.Collections
component {
	void function sort(required any list, any comparator) {}
	void function reverse(required any list) {}
	void function shuffle(required any list, any rnd) {}
	void function swap(required any list, required numeric i, required numeric j) {}
	void function fill(required any list, required any obj) {}
	void function copy(required any dest, required any src) {}
	void function rotate(required any list, required numeric distance) {}
	boolean function replaceAll(required any list, required any oldVal, required any newVal) {}
	boolean function addAll(required any c, any elements) {}
	boolean function disjoint(required any c1, required any c2) {}
	numeric function binarySearch(required any list, required any key, any comparator) {}
	numeric function frequency(required any c, required any o) {}
	any function min(required any coll, any comp) {}
	any function max(required any coll, any comp) {}
	any function emptyList() {}
	any function emptyMap() {}
	any function emptySet() {}
	any function singleton(required any o) {}
	any function singletonList(required any o) {}
	any function singletonMap(required any key, required any value) {}
	any function unmodifiableList(required any list) {}
	any function unmodifiableMap(required any m) {}
	any function unmodifiableSet(required any s) {}
	any function unmodifiableCollection(required any c) {}
	any function synchronizedList(required any list) {}
	any function synchronizedMap(required any m) {}
	any function synchronizedSet(required any s) {}
	any function synchronizedCollection(required any c) {}
	any function reverseOrder(any cmp) {}
	java.util.ArrayList function list(required any e) {}
	java.util.Enumeration function enumeration(required any c) {}
}
