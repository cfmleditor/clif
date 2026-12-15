<!--- Java stub for com.lowagie.text.FontFactory --->
<cfcomponent>
	<cffunction name="getFont" output="false" returntype="com.lowagie.text.Font"><cfargument name="fontname" type="string" required="true"><cfargument name="size" type="numeric"><cfargument name="style" type="numeric"><cfargument name="color" type="any"></cffunction>
	<cffunction name="getRegisteredFamilies" output="false"></cffunction>
	<cffunction name="registerDirectories" output="false"></cffunction>
	<cffunction name="registerDirectory" output="false"><cfargument name="dir" type="string" required="true"></cffunction>
	<cffunction name="getRegisteredFonts" output="false"></cffunction>
	<cffunction name="contains" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getFontImp" output="false"></cffunction>
	<cffunction name="isRegistered" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="register" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="registerFamily" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="setFontImp" output="false"><cfargument name="arg1" type="any"></cffunction>
</cfcomponent>
