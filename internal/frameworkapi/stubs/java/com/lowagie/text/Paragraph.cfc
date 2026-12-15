<!--- Java stub for com.lowagie.text.Paragraph --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="com.lowagie.text.Paragraph"><cfargument name="text" type="any"><cfargument name="font" type="any"></cffunction>
	<cffunction name="add" output="false"><cfargument name="element" type="any" required="true"></cffunction>
	<cffunction name="setLeading" output="false"><cfargument name="leading" type="numeric" required="true"></cffunction>
	<cffunction name="setAlignment" output="false"><cfargument name="alignment" type="numeric" required="true"></cffunction>
	<cffunction name="addAll" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="addFirst" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="addLast" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="clear" output="false"></cffunction>
	<cffunction name="clone" output="false"></cffunction>
	<cffunction name="contains" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="containsAll" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="ensureCapacity" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="forEach" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="get" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAlignment" output="false"></cffunction>
	<cffunction name="getChunks" output="false" returntype="java.util.ArrayList"></cffunction>
	<cffunction name="getContent" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getExtraParagraphSpace" output="false"></cffunction>
	<cffunction name="getFirst" output="false"></cffunction>
	<cffunction name="getFirstLineIndent" output="false"></cffunction>
	<cffunction name="getFont" output="false" returntype="com.lowagie.text.Font"></cffunction>
	<cffunction name="getHyphenation" output="false"></cffunction>
	<cffunction name="getIndentationLeft" output="false"></cffunction>
	<cffunction name="getIndentationRight" output="false"></cffunction>
	<cffunction name="getInstance" output="false" returntype="com.lowagie.text.Phrase"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="getKeepTogether" output="false"></cffunction>
	<cffunction name="getLast" output="false"></cffunction>
	<cffunction name="getLeading" output="false"></cffunction>
	<cffunction name="getMultipliedLeading" output="false"></cffunction>
	<cffunction name="getSpacingAfter" output="false"></cffunction>
	<cffunction name="getSpacingBefore" output="false"></cffunction>
	<cffunction name="getTotalLeading" output="false"></cffunction>
	<cffunction name="hasLeading" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="indexOf" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="isContent" output="false"></cffunction>
	<cffunction name="isEmpty" output="false"></cffunction>
	<cffunction name="isNestable" output="false"></cffunction>
	<cffunction name="iterator" output="false"></cffunction>
	<cffunction name="lastIndexOf" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="listIterator" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="process" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="remove" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="removeAll" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="removeFirst" output="false"></cffunction>
	<cffunction name="removeIf" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="removeLast" output="false"></cffunction>
	<cffunction name="replaceAll" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="retainAll" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="set" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="setExtraParagraphSpace" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setFirstLineIndent" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setFont" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setHyphenation" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setIndentationLeft" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setIndentationRight" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setKeepTogether" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setMultipliedLeading" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setSpacingAfter" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setSpacingBefore" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="size" output="false"></cffunction>
	<cffunction name="sort" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="spacingAfter" output="false"></cffunction>
	<cffunction name="spacingBefore" output="false"></cffunction>
	<cffunction name="spliterator" output="false"></cffunction>
	<cffunction name="subList" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="toArray" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="trimToSize" output="false"></cffunction>
	<cffunction name="type" output="false"></cffunction>
</cfcomponent>
