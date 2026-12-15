// Stub for java.text.NumberFormat
component {
	java.text.NumberFormat function getInstance(any locale) {}
	java.text.NumberFormat function getNumberInstance(any locale) {}
	java.text.NumberFormat function getIntegerInstance(any locale) {}
	java.text.NumberFormat function getCurrencyInstance(any locale) {}
	java.text.NumberFormat function getPercentInstance(any locale) {}
	string function format(required any number) {}
	any function parse(required string source) {}
	void function setGroupingUsed(required boolean newValue) {}
	void function setMaximumFractionDigits(required numeric newValue) {}
	void function setMinimumFractionDigits(required numeric newValue) {}
	void function setMaximumIntegerDigits(required numeric newValue) {}
	void function setMinimumIntegerDigits(required numeric newValue) {}
	void function setCurrency(required any currency) {}
	java.util.Currency function getCurrency() {}
	void function setRoundingMode(required any roundingMode) {}
}
