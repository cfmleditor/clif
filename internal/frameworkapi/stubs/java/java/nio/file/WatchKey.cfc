// Stub for java.nio.file.WatchKey
component {
	boolean function isValid() {}
	/**
	 * @return java.nio.file.WatchEvent[]
	 */
	array function pollEvents() {}
	boolean function reset() {}
	void function cancel() {}
	java.nio.file.Path function watchable() {}
}
