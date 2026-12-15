// Stub for org.hibernate.criterion.Projections
component {
	any function projectionList() {}
	any function rowCount() {}
	any function count(required string propertyName) {}
	any function countDistinct(required string propertyName) {}
	any function distinct(required any proj) {}
	any function max(required string propertyName) {}
	any function min(required string propertyName) {}
	any function avg(required string propertyName) {}
	any function sum(required string propertyName) {}
	any function groupProperty(required string propertyName) {}
	any function property(required string propertyName) {}
	any function id() {}
	any function alias(required any projection, required string alias) {}
	any function sqlProjection(required string sql, required array columnAliases, required array types) {}
	any function sqlGroupProjection(required string sql, required string groupBy, required array columnAliases, required array types) {}
}
