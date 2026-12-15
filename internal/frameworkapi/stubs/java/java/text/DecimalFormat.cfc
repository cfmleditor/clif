// Stub for java.text.DecimalFormat
component extends="java.text.NumberFormat" {
	java.text.DecimalFormat function init(string pattern, any symbols) {}
	void function applyPattern(required string pattern) {}
	string function toPattern() {}
	void function setParseBigDecimal(required boolean newValue) {}
	boolean function isParseBigDecimal() {}
}
