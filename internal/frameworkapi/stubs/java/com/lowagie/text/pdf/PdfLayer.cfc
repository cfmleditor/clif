<!--- Java stub for com.lowagie.text.pdf.PdfLayer --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="com.lowagie.text.pdf.PdfLayer"><cfargument name="name" type="string" required="true"><cfargument name="writer" type="any" required="true"></cffunction>
	<cffunction name="setOnPanel" output="false"><cfargument name="onPanel" type="boolean" required="true"></cffunction>
	<cffunction name="setPrint" output="false"><cfargument name="subtype" type="string" required="true"><cfargument name="print" type="boolean" required="true"></cffunction>
	<cffunction name="addChild" output="false"><cfargument name="child" type="any" required="true"></cffunction>
	<cffunction name="canBeInObjStm" output="false"></cffunction>
	<cffunction name="contains" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="createTitle" output="false" returntype="com.lowagie.text.pdf.PdfLayer"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="get" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAsArray" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAsBoolean" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAsDict" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAsIndirectObject" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAsName" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAsNumber" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAsStream" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAsString" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getBytes" output="false"></cffunction>
	<cffunction name="getChildren" output="false" returntype="java.util.ArrayList"></cffunction>
	<cffunction name="getDirectObject" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getIndRef" output="false"></cffunction>
	<cffunction name="getKeys" output="false"></cffunction>
	<cffunction name="getParent" output="false" returntype="com.lowagie.text.pdf.PdfLayer"></cffunction>
	<cffunction name="getPdfObject" output="false"></cffunction>
	<cffunction name="getRef" output="false"></cffunction>
	<cffunction name="isArray" output="false"></cffunction>
	<cffunction name="isBoolean" output="false"></cffunction>
	<cffunction name="isCatalog" output="false"></cffunction>
	<cffunction name="isDictionary" output="false"></cffunction>
	<cffunction name="isFont" output="false"></cffunction>
	<cffunction name="isIndirect" output="false"></cffunction>
	<cffunction name="isName" output="false"></cffunction>
	<cffunction name="isNull" output="false"></cffunction>
	<cffunction name="isNumber" output="false"></cffunction>
	<cffunction name="isOn" output="false"></cffunction>
	<cffunction name="isOnPanel" output="false"></cffunction>
	<cffunction name="isOutlineTree" output="false"></cffunction>
	<cffunction name="isPage" output="false"></cffunction>
	<cffunction name="isPages" output="false"></cffunction>
	<cffunction name="isStream" output="false"></cffunction>
	<cffunction name="isString" output="false"></cffunction>
	<cffunction name="length" output="false"></cffunction>
	<cffunction name="merge" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="mergeDifferent" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="put" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="putAll" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="putEx" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="remove" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setCreatorInfo" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="setExport" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setIndRef" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setLanguage" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="setName" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setOn" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setView" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setZoom" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="size" output="false"></cffunction>
	<cffunction name="toPdf" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="type" output="false"></cffunction>
</cfcomponent>
