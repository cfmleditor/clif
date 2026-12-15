// Stub for java.time.Period
component {
	java.time.Period function of(required numeric years, required numeric months, required numeric days) {}
	java.time.Period function ofYears(required numeric years) {}
	java.time.Period function ofMonths(required numeric months) {}
	java.time.Period function ofWeeks(required numeric weeks) {}
	java.time.Period function ofDays(required numeric days) {}
	java.time.Period function parse(required string text) {}
	java.time.Period function between(required any startDateInclusive, required any endDateExclusive) {}
	numeric function getYears() {}
	numeric function getMonths() {}
	numeric function getDays() {}
	numeric function toTotalMonths() {}
	boolean function isZero() {}
	boolean function isNegative() {}
	java.time.Period function plus(required any amountToAdd) {}
	java.time.Period function plusYears(required numeric yearsToAdd) {}
	java.time.Period function plusMonths(required numeric monthsToAdd) {}
	java.time.Period function plusDays(required numeric daysToAdd) {}
	java.time.Period function minus(required any amountToSubtract) {}
	java.time.Period function minusYears(required numeric yearsToSubtract) {}
	java.time.Period function minusMonths(required numeric monthsToSubtract) {}
	java.time.Period function minusDays(required numeric daysToSubtract) {}
	java.time.Period function negated() {}
	java.time.Period function normalized() {}
	string function toString() {}
}
