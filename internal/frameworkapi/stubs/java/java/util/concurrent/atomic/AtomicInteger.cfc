// Stub for java.util.concurrent.atomic.AtomicInteger
component {
	java.util.concurrent.atomic.AtomicInteger function init(numeric initialValue) {}
	numeric function get() {}
	void function set(required numeric newValue) {}
	void function lazySet(required numeric newValue) {}
	numeric function getAndSet(required numeric newValue) {}
	boolean function compareAndSet(required numeric expect, required numeric update) {}
	numeric function getAndIncrement() {}
	numeric function getAndDecrement() {}
	numeric function getAndAdd(required numeric delta) {}
	numeric function incrementAndGet() {}
	numeric function decrementAndGet() {}
	numeric function addAndGet(required numeric delta) {}
	numeric function intValue() {}
	numeric function longValue() {}
	string function toString() {}
}
