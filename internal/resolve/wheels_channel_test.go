package resolve

import (
	"strings"
	"testing"
)

func TestWheelsChannelAdapter(t *testing.T) {
	const factory = `component {
 public any function $getChannelEngine(string adapter=""){
 if(!len(arguments.adapter)){
 if(structKeyExists(application,"wheels") && structKeyExists(application.wheels,"channelAdapter")){
 local.adapterType=application.wheels.channelAdapter;
 }else{local.adapterType="memory";}
 }else{local.adapterType=arguments.adapter;}
 if(local.adapterType=="database"){
 if(!structKeyExists(application,"wheels") || !structKeyExists(application.wheels,"channelDatabaseEngine")){
 lock name="wheelsChannelDatabaseEngine" timeout="10"{
 if(!structKeyExists(application,"wheels") || !structKeyExists(application.wheels,"channelDatabaseEngine")){
 application.wheels.channelDatabaseEngine=createObject("component","wheels.channel.DatabaseAdapter").init();
 }
 }
 }
 return application.wheels.channelDatabaseEngine;
 }
 if(local.adapterType=="memory"){
 if(!structKeyExists(application,"wheels") || !structKeyExists(application.wheels,"channelEngine")){
 lock name="wheelsChannelEngine" timeout="10"{
 if(!structKeyExists(application,"wheels") || !structKeyExists(application.wheels,"channelEngine")){
 application.wheels.channelEngine=createObject("component","wheels.Channel").init();
 }
 }
 }
 return application.wheels.channelEngine;
 }
 throw(message="unknown");
 }
 }`

	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"", "", true},
		{"local.adapterType=arguments.adapter;", "local.adapterType=other;", false},
		{"return application.wheels.channelEngine;", "return other;", false},
		{"wheels.Channel\"", "other.Channel\"", false},
		{"function init(){return this;}", "function init(){return other;}", false},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"wheels/Global.cfc":                  strings.Replace(factory, tc.from, tc.to, 1),
			"wheels/Channel.cfc":                 strings.Replace(`component {public Channel function init(){return this;} function subscribe(){}}`, tc.from, tc.to, 1),
			"wheels/channel/DatabaseAdapter.cfc": `component {public DatabaseAdapter function init(){return this;} function poll(){}}`,
			"Demo.cfc": `component extends="wheels.Global"{
 function run(adapter){
 local.engine=$getChannelEngine("memory");
 local.engine.subscribe();
 local.engine.poll();
 local.db=$getChannelEngine(adapter="database");
 local.db.poll();
 local.db.subscribe();
 local.unknown=$getChannelEngine(arguments.adapter);
 local.unknown.subscribe();
 local.configured=$getChannelEngine();
 local.configured.subscribe();
 }
 }`,
		})

		got := reasonsIn(t, dir, "Demo.cfc")
		if why, ok := got["local.engine.subscribe"]; !ok || (why == "") != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}

		if tc.want {
			for key, want := range map[string]bool{"local.engine.poll": false, "local.db.poll": true, "local.db.subscribe": false, "local.unknown.subscribe": false, "local.configured.subscribe": false} {
				if why, ok := got[key]; !ok || (why == "") != want {
					t.Errorf("%s: %v", key, got)
				}
			}
		}
	}
}
