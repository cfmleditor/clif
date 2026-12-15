// Stub for org.hibernate.Transaction
component {
	void function begin() {}
	void function commit() {}
	void function rollback() {}
	void function setRollbackOnly() {}
	boolean function getRollbackOnly() {}
	boolean function isActive() {}
	void function setTimeout(required numeric seconds) {}
	numeric function getTimeout() {}
	any function getStatus() {}
}
