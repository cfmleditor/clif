<!--- Java stub for org.apache.lucene.search.FuzzyQuery --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="org.apache.lucene.search.FuzzyQuery"><cfargument name="term" type="any" required="true"><cfargument name="maxEdits" type="numeric"><cfargument name="prefixLength" type="numeric"></cffunction>
	<cffunction name="createWeight" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="floatToEdits" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="getAutomata" output="false"></cffunction>
	<cffunction name="getField" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getMaxEdits" output="false"></cffunction>
	<cffunction name="getPrefixLength" output="false"></cffunction>
	<cffunction name="getRewriteMethod" output="false"></cffunction>
	<cffunction name="getTerm" output="false" returntype="org.apache.lucene.index.Term"></cffunction>
	<cffunction name="getTermsEnum" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getTranspositions" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="rewrite" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setRewriteMethod" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="visit" output="false"><cfargument name="arg1" type="any"></cffunction>
</cfcomponent>
