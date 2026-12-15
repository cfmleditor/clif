// Stub for java.util.concurrent.TimeUnit
component {
	java.util.concurrent.TimeUnit function valueOf(required string name) {}
	array function values() {}
	numeric function convert(required numeric sourceDuration, required any sourceUnit) {}
	numeric function toNanos(required numeric duration) {}
	numeric function toMicros(required numeric duration) {}
	numeric function toMillis(required numeric duration) {}
	numeric function toSeconds(required numeric duration) {}
	numeric function toMinutes(required numeric duration) {}
	numeric function toHours(required numeric duration) {}
	numeric function toDays(required numeric duration) {}
	void function sleep(required numeric timeout) {}
}
