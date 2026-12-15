// Stub for java.util.Calendar
component {
	java.util.Calendar function getInstance(any zoneOrLocale, any locale) {}
	java.util.Date function getTime() {}
	void function setTime(required any date) {}
	numeric function getTimeInMillis() {}
	void function setTimeInMillis(required numeric millis) {}
	numeric function get(required numeric field) {}
	void function set(required numeric field, required numeric value, numeric day, numeric hour, numeric minute, numeric second) {}
	void function add(required numeric field, required numeric amount) {}
	void function roll(required numeric field, required any upOrAmount) {}
	void function clear(numeric field) {}
	java.util.TimeZone function getTimeZone() {}
	void function setTimeZone(required any value) {}
	boolean function before(required any when) {}
	boolean function after(required any when) {}
	numeric function compareTo(required any anotherCalendar) {}
	numeric function getActualMaximum(required numeric field) {}
	numeric function getActualMinimum(required numeric field) {}
	any function toInstant() {}
}
