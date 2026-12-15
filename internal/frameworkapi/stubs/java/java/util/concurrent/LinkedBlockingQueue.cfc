// Stub for java.util.concurrent.LinkedBlockingQueue
component {
	java.util.concurrent.LinkedBlockingQueue function init(any capacityOrCollection) {}
	boolean function add(required any e) {}
	boolean function offer(required any e, numeric timeout, any unit) {}
	void function put(required any e) {}
	any function poll(numeric timeout, any unit) {}
	any function take() {}
	any function peek() {}
	boolean function remove(required any o) {}
	boolean function contains(required any o) {}
	boolean function isEmpty() {}
	numeric function size() {}
	numeric function remainingCapacity() {}
	numeric function drainTo(required any c, numeric maxElements) {}
	void function clear() {}
	array function toArray() {}
}
