<!--- Java stub for org.apache.lucene.search.BooleanQuery --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="org.apache.lucene.search.BooleanQuery"></cffunction>
	<cffunction name="add" output="false"><cfargument name="clause" type="any" required="true"><cfargument name="occur" type="any"></cffunction>
	<cffunction name="build" output="false"></cffunction>
	<cffunction name="setMaxClauseCount" output="false"><cfargument name="count" type="numeric" required="true"></cffunction>
	<cffunction name="clauses" output="false"></cffunction>
	<cffunction name="createWeight" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getMaxClauseCount" output="false"></cffunction>
	<cffunction name="getMinimumNumberShouldMatch" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="iterator" output="false"></cffunction>
	<cffunction name="rewrite" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="visit" output="false"><cfargument name="arg1" type="any"></cffunction>
</cfcomponent>
