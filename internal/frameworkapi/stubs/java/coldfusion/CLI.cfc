<!--- Stub for the cli object Adobe ColdFusion provides to scripts run from its command line (cf.sh / cf.bat), as prs/upgrade.cfm is; provides LSP resolution only --->
<cfcomponent>
	<cffunction name="getArgs" output="false"></cffunction>
	<cffunction name="getArg" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getNamedArg" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getNamedArgs" output="false"></cffunction>
	<cffunction name="read" output="false"></cffunction>
	<cffunction name="write" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="writeln" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="writeError" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="exit" output="false"><cfargument name="arg1" type="any" required="false"></cffunction>
</cfcomponent>
