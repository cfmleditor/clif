// Stub for java.util.Properties
component {
	java.util.Properties function init(any defaults) {}
	void function load(required any inStream) {}
	void function loadFromXML(required any inStream) {}
	void function store(required any out, string comments) {}
	void function storeToXML(required any os, string comment, string encoding) {}
	string function getProperty(required string key, string defaultValue) {}
	any function setProperty(required string key, required string value) {}
	java.util.Enumeration function propertyNames() {}
	any function stringPropertyNames() {}
	any function get(required any key) {}
	any function put(required any key, required any value) {}
	any function remove(required any key) {}
	boolean function containsKey(required any key) {}
	boolean function isEmpty() {}
	numeric function size() {}
	any function keySet() {}
	any function entrySet() {}
	void function clear() {}
}
