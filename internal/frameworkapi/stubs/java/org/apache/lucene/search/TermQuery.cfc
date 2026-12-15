<!--- Java stub for org.apache.lucene.search.TermQuery --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="org.apache.lucene.search.TermQuery"><cfargument name="term" type="any" required="true"></cffunction>
	<cffunction name="setBoost" output="false"><cfargument name="boost" type="numeric" required="true"></cffunction>
	<cffunction name="createWeight" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getTerm" output="false" returntype="org.apache.lucene.index.Term"></cffunction>
	<cffunction name="getTermStates" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="rewrite" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="visit" output="false"><cfargument name="arg1" type="any"></cffunction>
</cfcomponent>
