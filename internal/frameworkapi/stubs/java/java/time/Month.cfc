// Stub for java.time.Month
component {
	java.time.Month function of(required numeric month) {}
	java.time.Month function valueOf(required string name) {}
	array function values() {}
	numeric function getValue() {}
	string function getDisplayName(required any style, required any locale) {}
	numeric function length(required boolean leapYear) {}
	numeric function minLength() {}
	numeric function maxLength() {}
	numeric function firstDayOfYear(required boolean leapYear) {}
	java.time.Month function firstMonthOfQuarter() {}
	java.time.Month function plus(required numeric months) {}
	java.time.Month function minus(required numeric months) {}
}
