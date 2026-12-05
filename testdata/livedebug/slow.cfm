<cfset a = 1>
<cfloop from="1" to="40" index="i">
<cfset a = a + i>
<cfset sleep(250)>
</cfloop>
<cfoutput>done #a#</cfoutput>
