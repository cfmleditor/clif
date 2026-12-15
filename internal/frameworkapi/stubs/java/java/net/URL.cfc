<!--- Java stub for java.net.URL - provides LSP resolution for createObject('java','java.net.URL') --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="java.net.URL"><cfargument name="spec" type="string" required="true"></cffunction>
	<cffunction name="openConnection" output="false" returntype="java.net.HttpURLConnection"></cffunction>
	<cffunction name="openStream" output="false"></cffunction>
	<cffunction name="getProtocol" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getHost" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getPath" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="toFile" output="false"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAuthority" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getContent" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getDefaultPort" output="false"></cffunction>
	<cffunction name="getFile" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getPort" output="false"></cffunction>
	<cffunction name="getQuery" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getRef" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getUserInfo" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="of" output="false" returntype="java.net.URL"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="sameFile" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setURLStreamHandlerFactory" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="toExternalForm" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="toURI" output="false" returntype="java.net.URI"></cffunction>
</cfcomponent>
