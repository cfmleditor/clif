// Stub for java.util.concurrent.atomic.AtomicBoolean
component {
	java.util.concurrent.atomic.AtomicBoolean function init(boolean initialValue) {}
	boolean function get() {}
	void function set(required boolean newValue) {}
	void function lazySet(required boolean newValue) {}
	boolean function getAndSet(required boolean newValue) {}
	boolean function compareAndSet(required boolean expect, required boolean update) {}
	string function toString() {}
}
