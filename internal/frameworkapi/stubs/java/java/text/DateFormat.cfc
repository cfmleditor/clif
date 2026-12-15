// Stub for java.text.DateFormat
component {
	java.text.DateFormat function getInstance() {}
	java.text.DateFormat function getDateInstance(numeric style, any locale) {}
	java.text.DateFormat function getTimeInstance(numeric style, any locale) {}
	java.text.DateFormat function getDateTimeInstance(numeric dateStyle, numeric timeStyle, any locale) {}
	string function format(required any date) {}
	java.util.Date function parse(required string source) {}
	void function setTimeZone(required any zone) {}
	java.util.TimeZone function getTimeZone() {}
	void function setCalendar(required any newCalendar) {}
	java.util.Calendar function getCalendar() {}
	void function setLenient(required boolean lenient) {}
	boolean function isLenient() {}
	void function setNumberFormat(required any newNumberFormat) {}
	java.text.NumberFormat function getNumberFormat() {}
}
