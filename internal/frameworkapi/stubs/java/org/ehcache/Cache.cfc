// Stub for org.ehcache.Cache
component {
	any function get(required any key) {}
	struct function getAll(required any keys) {}
	void function put(required any key, required any value) {}
	void function putAll(required struct entries) {}
	any function putIfAbsent(required any key, required any value) {}
	boolean function containsKey(required any key) {}
	void function remove(required any key, any value) {}
	void function removeAll(required any keys) {}
	any function replace(required any key, required any oldOrNewValue, any newValue) {}
	void function clear() {}
	any function iterator() {}
}
