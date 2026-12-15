// Stub for java.nio.file.FileSystem
component {
	java.nio.file.WatchService function newWatchService() {}
	java.nio.file.Path function getPath(required string first, any more) {}
	string function getSeparator() {}
	boolean function isOpen() {}
	boolean function isReadOnly() {}
	any function getRootDirectories() {}
	any function getFileStores() {}
	any function supportedFileAttributeViews() {}
	any function getPathMatcher(required string syntaxAndPattern) {}
	any function provider() {}
	void function close() {}
}
