// Stub for java.util.ResourceBundle
component {
	java.util.ResourceBundle function getBundle(required string baseName, any locale, any loader) {}
	string function getString(required string key) {}
	array function getStringArray(required string key) {}
	any function getObject(required string key) {}
	java.util.Enumeration function getKeys() {}
	any function keySet() {}
	boolean function containsKey(required string key) {}
	java.util.Locale function getLocale() {}
	void function clearCache(any loader) {}
}
