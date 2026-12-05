<cfparam name="url.id" default="1">
<cfset greeting = "hello">
<cfset data = {a=1, b=[10,20,30]}>
<cfloop from="1" to="3" index="i">
<cfset total = (isDefined("total") ? total : 0) + i>
</cfloop>
<cfoutput>#greeting# #url.id# #total#</cfoutput>
