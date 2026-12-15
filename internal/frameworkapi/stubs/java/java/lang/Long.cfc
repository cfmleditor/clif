// Stub for java.lang.Long
component {
	java.lang.Long function init(required any value) {}
	numeric function parseLong(required string s, numeric radix) {}
	java.lang.Long function valueOf(required any value, numeric radix) {}
	string function toString(numeric i, numeric radix) {}
	string function toHexString(required numeric i) {}
	string function toBinaryString(required numeric i) {}
	numeric function longValue() {}
	numeric function intValue() {}
	numeric function doubleValue() {}
	numeric function compare(required numeric x, required numeric y) {}
	numeric function compareTo(required any anotherLong) {}
	numeric function max(required numeric a, required numeric b) {}
	numeric function min(required numeric a, required numeric b) {}
	numeric function sum(required numeric a, required numeric b) {}
}
