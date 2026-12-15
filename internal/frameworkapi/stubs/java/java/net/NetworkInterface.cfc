<!--- Java stub for java.net.NetworkInterface - provides LSP resolution for createObject('java','java.net.NetworkInterface') --->
<cfcomponent>
	<cffunction name="getByInetAddress" output="false" returntype="java.net.NetworkInterface"><cfargument name="addr" type="any" required="true"></cffunction>
	<cffunction name="getHardwareAddress" output="false"></cffunction>
	<cffunction name="getNetworkInterfaces" output="false"></cffunction>
	<cffunction name="getName" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getByIndex" output="false" returntype="java.net.NetworkInterface"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getByName" output="false" returntype="java.net.NetworkInterface"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getDisplayName" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getIndex" output="false"></cffunction>
	<cffunction name="getInetAddresses" output="false"></cffunction>
	<cffunction name="getInterfaceAddresses" output="false"></cffunction>
	<cffunction name="getMTU" output="false"></cffunction>
	<cffunction name="getParent" output="false" returntype="java.net.NetworkInterface"></cffunction>
	<cffunction name="getSubInterfaces" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="inetAddresses" output="false"></cffunction>
	<cffunction name="isLoopback" output="false"></cffunction>
	<cffunction name="isPointToPoint" output="false"></cffunction>
	<cffunction name="isUp" output="false"></cffunction>
	<cffunction name="isVirtual" output="false"></cffunction>
	<cffunction name="networkInterfaces" output="false"></cffunction>
	<cffunction name="subInterfaces" output="false"></cffunction>
	<cffunction name="supportsMulticast" output="false"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
</cfcomponent>
