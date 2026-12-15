<!--- Java stub for java.awt.Color - provides LSP resolution for createObject('java','java.awt.Color') --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="java.awt.Color"><cfargument name="r" type="numeric"><cfargument name="g" type="numeric"><cfargument name="b" type="numeric"></cffunction>
	<cffunction name="getHSBColor" output="false" returntype="java.awt.Color"><cfargument name="h" type="numeric" required="true"><cfargument name="s" type="numeric" required="true"><cfargument name="b" type="numeric" required="true"></cffunction>
	<cffunction name="decode" output="false" returntype="java.awt.Color"><cfargument name="nm" type="string" required="true"></cffunction>
	<cffunction name="getRed" output="false"></cffunction>
	<cffunction name="getGreen" output="false"></cffunction>
	<cffunction name="getBlue" output="false"></cffunction>
	<cffunction name="HSBtoRGB" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="RGBtoHSB" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"><cfargument name="arg4" type="any"></cffunction>
	<cffunction name="brighter" output="false" returntype="java.awt.Color"></cffunction>
	<cffunction name="createContext" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"><cfargument name="arg4" type="any"><cfargument name="arg5" type="any"></cffunction>
	<cffunction name="darker" output="false" returntype="java.awt.Color"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAlpha" output="false"></cffunction>
	<cffunction name="getColor" output="false" returntype="java.awt.Color"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="getColorComponents" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="getColorSpace" output="false"></cffunction>
	<cffunction name="getComponents" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="getRGB" output="false"></cffunction>
	<cffunction name="getRGBColorComponents" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getRGBComponents" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getTransparency" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
</cfcomponent>
