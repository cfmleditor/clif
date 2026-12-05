<!---
    Test fixture for internal/cfdebug. ColdFusion would compile this
    template to a JVM class; the test plays that class with
    ../java/cfindex2ecfm1234567.java, whose statements sit on the lines of
    the CFML below that they stand for. Lines 1-15 are this comment, which
    covers the Java class's header.

    The debugger is never told about the Java file: it sees a class whose
    SourceFile is /srv/www/index.cfm and line numbers that are this file's,
    which is all ColdFusion's own compiled classes give it, and it shows
    this file as the source through a --map of /srv/www to this directory.



--->
<cfparam name="url.id" default="0">
<cfset greeting = "hello">
<cfset user = {name: "Ada", roles: ["admin", "dev"]}>
<cfset total = 0>
<cfloop from="1" to="3" index="i">
    <cfset total += i>
</cfloop>
<cfinclude template="lib/utils.cfm">
<cfoutput>#greeting# #total#</cfoutput>
