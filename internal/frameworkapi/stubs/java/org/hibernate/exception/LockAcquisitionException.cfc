// Stub for org.hibernate.exception.LockAcquisitionException
component extends="java.lang.RuntimeException" {
	org.hibernate.exception.LockAcquisitionException function init(string message, any cause) {}
	string function getSQL() {}
	string function getSQLState() {}
	numeric function getErrorCode() {}
}
