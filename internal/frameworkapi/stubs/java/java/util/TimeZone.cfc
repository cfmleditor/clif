// Stub for java.util.TimeZone
component {
	java.util.TimeZone function getDefault() {}
	java.util.TimeZone function getTimeZone(required any id) {}
	array function getAvailableIDs(numeric rawOffset) {}
	string function getID() {}
	string function getDisplayName(boolean daylight, numeric style, any locale) {}
	numeric function getOffset(required numeric date) {}
	numeric function getRawOffset() {}
	numeric function getDSTSavings() {}
	boolean function inDaylightTime(required any date) {}
	boolean function useDaylightTime() {}
	boolean function observesDaylightTime() {}
	boolean function hasSameRules(required any other) {}
	java.time.ZoneId function toZoneId() {}
	void function setDefault(required any zone) {}
	void function setID(required string id) {}
	void function setRawOffset(required numeric offsetMillis) {}
}
