// Stub for java.util.concurrent.atomic.AtomicReference
component {
	java.util.concurrent.atomic.AtomicReference function init(any initialValue) {}
	any function get() {}
	void function set(required any newValue) {}
	void function lazySet(required any newValue) {}
	any function getAndSet(required any newValue) {}
	boolean function compareAndSet(required any expect, required any update) {}
	string function toString() {}
}
