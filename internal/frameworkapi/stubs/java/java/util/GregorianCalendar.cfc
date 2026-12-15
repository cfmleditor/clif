// Stub for java.util.GregorianCalendar
component extends="java.util.Calendar" {
	java.util.GregorianCalendar function init(any yearOrZone, any monthOrLocale, numeric dayOfMonth, numeric hourOfDay, numeric minute, numeric second) {}
	boolean function isLeapYear(required numeric year) {}
	any function toZonedDateTime() {}
}
