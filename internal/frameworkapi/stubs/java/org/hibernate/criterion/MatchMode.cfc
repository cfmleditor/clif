// Stub for org.hibernate.criterion.MatchMode
component {
	property name="EXACT" type="org.hibernate.criterion.MatchMode";
	property name="START" type="org.hibernate.criterion.MatchMode";
	property name="END" type="org.hibernate.criterion.MatchMode";
	property name="ANYWHERE" type="org.hibernate.criterion.MatchMode";
	string function toMatchString(required string pattern) {}
}
