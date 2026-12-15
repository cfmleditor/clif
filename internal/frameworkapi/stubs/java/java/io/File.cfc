<!--- Java stub for java.io.File - provides LSP resolution for createObject('java','java.io.File') --->
<cfcomponent>
	<cffunction name="init" output="false" returntype="java.io.File"><cfargument name="pathname" type="string" required="true"></cffunction>
	<cffunction name="exists" output="false"></cffunction>
	<cffunction name="getName" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getPath" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getAbsolutePath" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="length" output="false"></cffunction>
	<cffunction name="delete" output="false"></cffunction>
	<cffunction name="mkdir" output="false"></cffunction>
	<cffunction name="mkdirs" output="false"></cffunction>
	<cffunction name="listFiles" output="false" returntype="java.io.File[]"></cffunction>
	<cffunction name="list" output="false"></cffunction>
	<cffunction name="isDirectory" output="false"></cffunction>
	<cffunction name="isFile" output="false"></cffunction>
	<cffunction name="getUsableSpace" output="false"></cffunction>
	<cffunction name="getClass" output="false"></cffunction>
	<cffunction name="canExecute" output="false"></cffunction>
	<cffunction name="canRead" output="false"></cffunction>
	<cffunction name="lastModified" output="false"></cffunction>
	<cffunction name="toPath" output="false" returntype="java.nio.file.Path"></cffunction>
	<cffunction name="toURI" output="false" returntype="java.net.URI"></cffunction>
	<cffunction name="canWrite" output="false"></cffunction>
	<cffunction name="compareTo" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="createNewFile" output="false"></cffunction>
	<cffunction name="createTempFile" output="false" returntype="java.io.File"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="deleteOnExit" output="false"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAbsoluteFile" output="false" returntype="java.io.File"></cffunction>
	<cffunction name="getCanonicalFile" output="false" returntype="java.io.File"></cffunction>
	<cffunction name="getCanonicalPath" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getFreeSpace" output="false"></cffunction>
	<cffunction name="getParent" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getParentFile" output="false" returntype="java.io.File"></cffunction>
	<cffunction name="getTotalSpace" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="isAbsolute" output="false"></cffunction>
	<cffunction name="isHidden" output="false"></cffunction>
	<cffunction name="listRoots" output="false"></cffunction>
	<cffunction name="renameTo" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setExecutable" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="setLastModified" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="setReadOnly" output="false"></cffunction>
	<cffunction name="setReadable" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="setWritable" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="toURL" output="false" returntype="java.net.URL"></cffunction>
</cfcomponent>
