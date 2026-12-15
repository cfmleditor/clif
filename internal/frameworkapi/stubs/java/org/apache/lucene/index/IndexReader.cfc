<!--- Java stub for org.apache.lucene.index.IndexReader --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="org.apache.lucene.index.IndexReader"></cffunction>
	<cffunction name="numDocs" output="false"></cffunction>
	<cffunction name="close" output="false"></cffunction>
	<cffunction name="maxDoc" output="false"></cffunction>
	<cffunction name="decRef" output="false"></cffunction>
	<cffunction name="docFreq" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="document" output="false" returntype="org.apache.lucene.document.Document"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getContext" output="false"></cffunction>
	<cffunction name="getDocCount" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getReaderCacheHelper" output="false"></cffunction>
	<cffunction name="getRefCount" output="false"></cffunction>
	<cffunction name="getSumDocFreq" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getSumTotalTermFreq" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getTermVector" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="getTermVectors" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="hasDeletions" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="incRef" output="false"></cffunction>
	<cffunction name="leaves" output="false"></cffunction>
	<cffunction name="numDeletedDocs" output="false"></cffunction>
	<cffunction name="registerParentReader" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="totalTermFreq" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="tryIncRef" output="false"></cffunction>
	<!--- Static in Lucene before 5: lucene/persist.cfc calls them on the branches for an older Lucene (MAJOR_VERSION below 5.2) --->
	<cffunction name="open" output="false" returntype="org.apache.lucene.index.IndexReader"><cfargument name="directory" type="any" required="true"></cffunction>
	<cffunction name="unlock" output="false"><cfargument name="directory" type="any" required="true"></cffunction>
</cfcomponent>
