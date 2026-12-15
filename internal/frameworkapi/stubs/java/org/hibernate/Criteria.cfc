// Stub for org.hibernate.Criteria
component {
	string function getAlias() {}
	org.hibernate.Criteria function add(required any criterion) {}
	org.hibernate.Criteria function addOrder(required any order) {}
	org.hibernate.Criteria function setProjection(required any projection) {}
	org.hibernate.Criteria function setFetchMode(required string associationPath, required any mode) {}
	org.hibernate.Criteria function setLockMode(required any lockModeOrAlias, any lockMode) {}
	org.hibernate.Criteria function createAlias(required string associationPath, required string alias, any joinType, any withClause) {}
	org.hibernate.Criteria function createCriteria(required string associationPath, string alias, any joinType, any withClause) {}
	org.hibernate.Criteria function setResultTransformer(required any resultTransformer) {}
	org.hibernate.Criteria function setMaxResults(required numeric maxResults) {}
	org.hibernate.Criteria function setFirstResult(required numeric firstResult) {}
	org.hibernate.Criteria function setFetchSize(required numeric fetchSize) {}
	org.hibernate.Criteria function setTimeout(required numeric timeout) {}
	org.hibernate.Criteria function setCacheable(required boolean cacheable) {}
	org.hibernate.Criteria function setCacheRegion(required string cacheRegion) {}
	org.hibernate.Criteria function setComment(required string comment) {}
	org.hibernate.Criteria function setFlushMode(required any flushMode) {}
	org.hibernate.Criteria function setCacheMode(required any cacheMode) {}
	org.hibernate.Criteria function setReadOnly(required boolean readOnly) {}
	array function list() {}
	any function uniqueResult() {}
	any function scroll(any scrollMode) {}
}
