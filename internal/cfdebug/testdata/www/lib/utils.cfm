<!---
    Test fixture for internal/cfdebug, included by ../index.cfm and played,
    line for line, by ../../java/cfutils2ecfm7654321.java, whose
    statements sit on the lines of the CFML they stand for.
--->

<cfparam name="variables.greeting" default="">
<cfset shout = uCase(greeting)>
<cfset len = len(shout)>
<cftry><cfthrow message="boom #len#"><cfcatch><cfset caught = cfcatch.message></cfcatch></cftry>
