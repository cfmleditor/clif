// Stub for org.slf4j.Logger
component {
	string function getName() {}
	boolean function isTraceEnabled() {}
	boolean function isDebugEnabled() {}
	boolean function isInfoEnabled() {}
	boolean function isWarnEnabled() {}
	boolean function isErrorEnabled() {}
	void function trace(required string msg, any arg1, any arg2) {}
	void function debug(required string msg, any arg1, any arg2) {}
	void function info(required string msg, any arg1, any arg2) {}
	void function warn(required string msg, any arg1, any arg2) {}
	void function error(required string msg, any arg1, any arg2) {}
}
