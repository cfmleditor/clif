// Stub for org.apache.commons.lang3.StringUtils
component {
	boolean function isEmpty(required any cs) {}
	boolean function isNotEmpty(required any cs) {}
	boolean function isBlank(required any cs) {}
	boolean function isNotBlank(required any cs) {}
	boolean function isNumeric(required any cs) {}
	boolean function isAlpha(required any cs) {}
	boolean function isAlphanumeric(required any cs) {}
	string function trim(required any str) {}
	string function trimToEmpty(required any str) {}
	string function trimToNull(required any str) {}
	string function strip(required any str, string stripChars) {}
	string function left(required any str, required numeric len) {}
	string function right(required any str, required numeric len) {}
	string function mid(required any str, required numeric pos, required numeric len) {}
	string function leftPad(required any str, required numeric size, any padStr) {}
	string function rightPad(required any str, required numeric size, any padStr) {}
	string function abbreviate(required any str, required numeric maxWidth) {}
	string function capitalize(required any str) {}
	string function uncapitalize(required any str) {}
	string function defaultString(required any str, string defaultStr) {}
	string function defaultIfBlank(required any str, required any defaultStr) {}
	string function defaultIfEmpty(required any str, required any defaultStr) {}
	string function join(required any iterableOrArray, any separator) {}
	array function split(required any str, string separatorChars, numeric max) {}
	string function replace(required any text, required string searchString, required string replacement, numeric max) {}
	string function remove(required any str, required string remove) {}
	string function removeStart(required any str, required string remove) {}
	string function removeEnd(required any str, required string remove) {}
	string function substringBefore(required any str, required string separator) {}
	string function substringAfter(required any str, required string separator) {}
	string function substringBetween(required any str, required string open, string close) {}
	boolean function startsWith(required any str, required any prefix) {}
	boolean function startsWithIgnoreCase(required any str, required any prefix) {}
	boolean function endsWith(required any str, required any suffix) {}
	boolean function endsWithIgnoreCase(required any str, required any suffix) {}
	boolean function contains(required any seq, required any searchSeq) {}
	boolean function containsIgnoreCase(required any str, required any searchStr) {}
	boolean function equals(required any cs1, required any cs2) {}
	boolean function equalsIgnoreCase(required any cs1, required any cs2) {}
	numeric function countMatches(required any str, required any sub) {}
	string function repeat(required any str, required numeric repeat) {}
	string function reverse(required any str) {}
}
