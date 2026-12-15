// Stub for org.hibernate.criterion.Order
component {
	org.hibernate.criterion.Order function asc(required string propertyName) {}
	org.hibernate.criterion.Order function desc(required string propertyName) {}
	org.hibernate.criterion.Order function ignoreCase() {}
	org.hibernate.criterion.Order function nulls(required any nullPrecedence) {}
}
