// Stub for java.lang.Integer
component {
	java.lang.Integer function init(required any value) {}
	numeric function parseInt(required string s, numeric radix) {}
	java.lang.Integer function valueOf(required any value, numeric radix) {}
	string function toString(numeric i, numeric radix) {}
	string function toHexString(required numeric i) {}
	string function toBinaryString(required numeric i) {}
	string function toOctalString(required numeric i) {}
	numeric function intValue() {}
	numeric function longValue() {}
	numeric function doubleValue() {}
	numeric function compare(required numeric x, required numeric y) {}
	numeric function compareTo(required any anotherInteger) {}
	numeric function max(required numeric a, required numeric b) {}
	numeric function min(required numeric a, required numeric b) {}
	numeric function sum(required numeric a, required numeric b) {}
}
