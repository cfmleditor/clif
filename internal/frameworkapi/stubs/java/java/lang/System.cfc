<!--- Java stub for java.lang.System - provides LSP resolution for createObject('java','java.lang.System') --->
<cfcomponent>
	<cffunction name="getProperty" output="false" returntype="java.lang.String"><cfargument name="key" type="string" required="true"></cffunction>
	<cffunction name="currentTimeMillis" output="false"></cffunction>
	<cffunction name="nanoTime" output="false"></cffunction>
	<cffunction name="getenv" output="false" returntype="java.lang.String"><cfargument name="name" type="string"></cffunction>
	<cffunction name="startswith" output="false"><cfargument name="prefix" type="string" required="true"></cffunction>
	<cffunction name="arraycopy" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"><cfargument name="arg4" type="any"><cfargument name="arg5" type="any"></cffunction>
	<cffunction name="clearProperty" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="console" output="false"></cffunction>
	<cffunction name="exit" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="gc" output="false"></cffunction>
	<cffunction name="getLogger" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="getProperties" output="false"></cffunction>
	<cffunction name="getSecurityManager" output="false"></cffunction>
	<cffunction name="identityHashCode" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="inheritedChannel" output="false"></cffunction>
	<cffunction name="lineSeparator" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="load" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="loadLibrary" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="mapLibraryName" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="runFinalization" output="false"></cffunction>
	<cffunction name="setErr" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setIn" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setOut" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setProperties" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setProperty" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="setSecurityManager" output="false"><cfargument name="arg1" type="any"></cffunction>
</cfcomponent>
