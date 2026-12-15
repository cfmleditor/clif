// Stub for java.text.MessageFormat
component {
	java.text.MessageFormat function init(required string pattern, any locale) {}
	string function format(required any patternOrArgs, any args) {}
	array function parse(required string source) {}
	void function applyPattern(required string pattern) {}
	string function toPattern() {}
	void function setLocale(required any locale) {}
	java.util.Locale function getLocale() {}
}
