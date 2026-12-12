package resolve

import (
	"strings"
	"testing"
)

func TestIndexedJsoupElement(t *testing.T) {
	dir := t.TempDir()
	src := `<cfcomponent>
<cffunction name="load">
<cfset lib=createObject("java","org.jsoup.Jsoup")>
<cfreturn lib>
</cffunction>
<cffunction name="read">
<cfset api=load()>
<cfset doc=api.parse(myText)>
<cfset nodes=doc.select("a")>
<cfset result=nodes[i].attr("href")>
<cfset typo=nodes[i].atrr("href")>
</cffunction>
</cfcomponent>`
	writeFiles(t, dir, map[string]string{"Good.cfc": src, "Other.cfc": strings.Replace(src, "org.jsoup.Jsoup", "other.Parser", 1), "Changed.cfc": strings.Replace(src, "<cfreturn", "<cfset lib=other><cfreturn", 1)})
	got := reasonsIn(t, dir, "Good.cfc")
	expectReasons(t, got, map[string]string{"nodes[i].attr": ""})

	if got["nodes[i].atrr"] == "" {
		t.Fatal(got)
	}

	for _, file := range []string{"Other.cfc", "Changed.cfc"} {
		if got := reasonsIn(t, dir, file); got["nodes[i].attr"] == "" {
			t.Fatal(file, got)
		}
	}
}

func TestColdBoxStreamBindings(t *testing.T) {
	dir := t.TempDir()

	const (
		ctx    = "coldbox/system/web/context/"
		router = "coldbox/system/web/routing/Router.cfc"
	)

	src := `component {function start(){
 SSE(callback:(raw)=>{raw.send("data");raw.sned("data");},other:(other)=>{other.send("data");});
 }}`
	writeFiles(t, dir, map[string]string{
		router: src, "Other.cfc": src, ctx + "SSEEmitter.cfc": `component {
 function init(required emitter){
 variables.emitter=arguments.emitter;
 }
 function send(data){variables.emitter.send(data);variables.emitter.sned(data);}
 }`, ctx + "RequestContext.cfc": `component {function sse(callback){var wrapped=new coldbox.system.web.context.SSEEmitter(raw);callback(wrapped);}}`,
		"Example.cfc": `component {
 private function build(){
 var event=prepareMock(new coldbox.system.web.context.RequestContext());
 return event;
 }
 function run(){
 var event=build();
 event.sse((e)=>{e.send("hello");e.sned("hello");});
 }
 }`,
	})
	got := reasonsIn(t, dir, router)
	expectReasons(t, got, map[string]string{"SSE": "", "raw.send": ""})

	if got["raw.sned"] == "" || got["other.send"] == "" {
		t.Fatal(got)
	}

	if got := reasonsIn(t, dir, "Other.cfc"); got["raw.send"] == "" || got["SSE"] == "" {
		t.Fatal(got)
	}

	got = reasonsIn(t, dir, ctx+"SSEEmitter.cfc")
	expectReasons(t, got, map[string]string{"variables.emitter.send": ""})

	if got["variables.emitter.sned"] == "" {
		t.Fatal(got)
	}

	got = reasonsIn(t, dir, "Example.cfc")
	expectReasons(t, got, map[string]string{"e.send": ""})

	if got["e.sned"] == "" {
		t.Fatal(got)
	}
}
