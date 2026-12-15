// Stub for com.fasterxml.jackson.databind.JsonNode
component {
	com.fasterxml.jackson.databind.JsonNode function get(required any fieldNameOrIndex) {}
	com.fasterxml.jackson.databind.JsonNode function path(required any fieldNameOrIndex) {}
	com.fasterxml.jackson.databind.JsonNode function at(required string jsonPtrExpr) {}
	boolean function has(required any fieldNameOrIndex) {}
	boolean function hasNonNull(required any fieldNameOrIndex) {}
	boolean function isObject() {}
	boolean function isArray() {}
	boolean function isTextual() {}
	boolean function isNumber() {}
	boolean function isInt() {}
	boolean function isLong() {}
	boolean function isDouble() {}
	boolean function isBoolean() {}
	boolean function isNull() {}
	boolean function isMissingNode() {}
	boolean function isEmpty() {}
	string function asText(string defaultValue) {}
	numeric function asInt(numeric defaultValue) {}
	numeric function asLong(numeric defaultValue) {}
	numeric function asDouble(numeric defaultValue) {}
	boolean function asBoolean(boolean defaultValue) {}
	string function textValue() {}
	numeric function intValue() {}
	numeric function longValue() {}
	numeric function doubleValue() {}
	boolean function booleanValue() {}
	numeric function size() {}
	any function fields() {}
	any function fieldNames() {}
	any function elements() {}
	string function toString() {}
	string function toPrettyString() {}
}
