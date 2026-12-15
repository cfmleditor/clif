// Stub for org.hibernate.criterion.Restrictions
component {
	any function eq(required string propertyName, required any value) {}
	any function ne(required string propertyName, required any value) {}
	any function eqOrIsNull(required string propertyName, any value) {}
	any function neOrIsNotNull(required string propertyName, any value) {}
	any function like(required string propertyName, required any value, any matchMode) {}
	any function ilike(required string propertyName, required any value, any matchMode) {}
	any function gt(required string propertyName, required any value) {}
	any function lt(required string propertyName, required any value) {}
	any function ge(required string propertyName, required any value) {}
	any function le(required string propertyName, required any value) {}
	any function between(required string propertyName, required any lo, required any hi) {}
	any function in(required string propertyName, required any values) {}
	any function isNull(required string propertyName) {}
	any function isNotNull(required string propertyName) {}
	any function isEmpty(required string propertyName) {}
	any function isNotEmpty(required string propertyName) {}
	any function sizeEq(required string propertyName, required numeric size) {}
	any function sizeNe(required string propertyName, required numeric size) {}
	any function sizeGt(required string propertyName, required numeric size) {}
	any function sizeLt(required string propertyName, required numeric size) {}
	any function sizeGe(required string propertyName, required numeric size) {}
	any function sizeLe(required string propertyName, required numeric size) {}
	any function eqProperty(required string propertyName, required string otherPropertyName) {}
	any function neProperty(required string propertyName, required string otherPropertyName) {}
	any function ltProperty(required string propertyName, required string otherPropertyName) {}
	any function leProperty(required string propertyName, required string otherPropertyName) {}
	any function gtProperty(required string propertyName, required string otherPropertyName) {}
	any function geProperty(required string propertyName, required string otherPropertyName) {}
	any function and(required any lhs, required any rhs) {}
	any function or(required any lhs, required any rhs) {}
	any function not(required any expression) {}
	any function conjunction() {}
	any function disjunction() {}
	any function allEq(required struct propertyNameValues) {}
	any function idEq(required any value) {}
	any function sqlRestriction(required string sql, any values, any types) {}
}
