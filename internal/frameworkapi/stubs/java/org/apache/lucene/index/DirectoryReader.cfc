<!--- Java stub for org.apache.lucene.index.DirectoryReader --->
<cfcomponent>
	<cffunction name="open" output="false" returntype="org.apache.lucene.index.DirectoryReader"><cfargument name="directory" type="any" required="true"></cffunction>
	<cffunction name="numDocs" output="false"></cffunction>
	<cffunction name="close" output="false"></cffunction>
	<cffunction name="maxDoc" output="false"></cffunction>
	<cffunction name="deleteDocuments" output="false"><cfargument name="query" type="any" required="true"></cffunction>
	<cffunction name="decRef" output="false"></cffunction>
	<cffunction name="directory" output="false"></cffunction>
	<cffunction name="docFreq" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="document" output="false" returntype="org.apache.lucene.document.Document"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getContext" output="false"></cffunction>
	<cffunction name="getDocCount" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getIndexCommit" output="false"></cffunction>
	<cffunction name="getReaderCacheHelper" output="false"></cffunction>
	<cffunction name="getRefCount" output="false"></cffunction>
	<cffunction name="getSumDocFreq" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getSumTotalTermFreq" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getTermVector" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="getTermVectors" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getVersion" output="false"></cffunction>
	<cffunction name="hasDeletions" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="incRef" output="false"></cffunction>
	<cffunction name="indexExists" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="isCurrent" output="false"></cffunction>
	<cffunction name="leaves" output="false"></cffunction>
	<cffunction name="listCommits" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="numDeletedDocs" output="false"></cffunction>
	<cffunction name="openIfChanged" output="false" returntype="org.apache.lucene.index.DirectoryReader"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="registerParentReader" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="totalTermFreq" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="tryIncRef" output="false"></cffunction>
</cfcomponent>
