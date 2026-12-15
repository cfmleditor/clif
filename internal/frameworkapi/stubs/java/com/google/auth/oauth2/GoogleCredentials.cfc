<!--- Java stub for com.google.auth.oauth2.GoogleCredentials --->
<cfcomponent>
	<cffunction name="fromStream" output="false" returntype="com.google.auth.oauth2.GoogleCredentials"><cfargument name="stream" type="any" required="true"></cffunction>
	<cffunction name="createScoped" output="false" returntype="com.google.auth.oauth2.GoogleCredentials"><cfargument name="scopes" type="any" required="true"></cffunction>
	<cffunction name="refreshAccessToken" output="false" returntype="com.google.auth.oauth2.AccessToken"></cffunction>
	<cffunction name="getAccessToken" output="false" returntype="com.google.auth.oauth2.AccessToken"></cffunction>
	<cffunction name="addChangeListener" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="create" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="createDelegated" output="false" returntype="com.google.auth.oauth2.GoogleCredentials"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="createScopedRequired" output="false"></cffunction>
	<cffunction name="createWithCustomRetryStrategy" output="false" returntype="com.google.auth.oauth2.GoogleCredentials"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="createWithQuotaProject" output="false" returntype="com.google.auth.oauth2.GoogleCredentials"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="equals" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getApplicationDefault" output="false" returntype="com.google.auth.oauth2.GoogleCredentials"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="getAuthenticationType" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getQuotaProjectId" output="false" returntype="java.lang.String"></cffunction>
	<cffunction name="getRequestMetadata" output="false"><cfargument name="arg1" type="any"><cfargument name="arg2" type="any"><cfargument name="arg3" type="any"></cffunction>
	<cffunction name="hasRequestMetadata" output="false"></cffunction>
	<cffunction name="hasRequestMetadataOnly" output="false"></cffunction>
	<cffunction name="hashCode" output="false"></cffunction>
	<cffunction name="init" output="false" returntype="com.google.auth.oauth2.GoogleCredentials"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="newBuilder" output="false"></cffunction>
	<cffunction name="refresh" output="false"></cffunction>
	<cffunction name="refreshIfExpired" output="false"></cffunction>
	<cffunction name="removeChangeListener" output="false"><cfargument name="arg1" type="any"></cffunction>
	<cffunction name="toBuilder" output="false"></cffunction>
	<cffunction name="toString" output="false" returntype="java.lang.String"></cffunction>
</cfcomponent>
