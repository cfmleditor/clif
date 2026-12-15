<!--- Java stub for java.lang.String - provides LSP resolution for createObject('java','java.lang.String') --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="java.lang.String"><cfargument name="value" type="any" required="true"></cffunction>
	<cffunction name="getBytes" output="false"><cfargument name="charset" type="string"></cffunction>
	<cffunction name="length" output="false"></cffunction>
	<cffunction name="substring" output="false" returntype="java.lang.String"><cfargument name="start" type="numeric" required="true"><cfargument name="end" type="numeric"></cffunction>
	<cffunction name="indexOf" output="false"><cfargument name="str" type="string" required="true"></cffunction>
	<cffunction name="replace" output="false" returntype="java.lang.String"><cfargument name="target" type="any" required="true"><cfargument name="replacement" type="any" required="true"></cffunction>
	<cffunction name="charAt" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="chars" output="false"></cffunction>
	<cffunction name="codePointAt" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="codePointBefore" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="codePointCount" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="codePoints" output="false"></cffunction>
	<cffunction name="compareTo" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="compareToFoldCase" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="compareToIgnoreCase" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="concat" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="contains" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="contentEquals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="copyValueOf" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="describeConstable" output="false"></cffunction>
	<cffunction name="endsWith" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="equalsFoldCase" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="equalsIgnoreCase" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="format" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="formatted" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getChars" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"><cfargument name="arg4" type="any"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="indent" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="intern" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="isBlank" output="false"></cffunction>
	<cffunction name="isEmpty" output="false"></cffunction>
	<cffunction name="join" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="lastIndexOf" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="lines" output="false"></cffunction>
	<cffunction name="matches" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="offsetByCodePoints" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="regionMatches" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"><cfargument name="arg4" type="any"><cfargument name="arg5" type="any"></cffunction>
	<cffunction name="repeat" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="replaceAll" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="replaceFirst" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="resolveConstantDesc" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="split" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="splitWithDelimiters" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="startsWith" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="strip" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="stripIndent" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="stripLeading" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="stripTrailing" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="subSequence" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="toCharArray" output="false"></cffunction>
	<cffunction name="toLowerCase" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="toUpperCase" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="transform" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="translateEscapes" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="trim" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="valueOf" output="false" returntype="java.lang.String"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
</cfcomponent>
