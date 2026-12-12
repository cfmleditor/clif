package resolve

import (
	"strings"
	"testing"
)

func TestCapturedSpecLocal(t *testing.T) {
	const source = `component extends="wheels.WheelsTest" {
 function run(){
 describe("outer", function(){
 var disk="";
 beforeEach(function(){
 disk=new Disk(config={name="local"});
 });
 it("reads",function(){
 disk.url();
 disk.missing();
 });
 });
 }
 }`

	for _, tc := range []struct {
		from, to string
		known    bool
	}{
		{"", "", true},
		{"disk.url();", "expect(function(){disk.url();});", true},
		{"wheels.WheelsTest", "testbox.system.BaseSpec", true},
		{"it(\"reads\",function(){", "it(\"reads\",function(disk){", false},
		{"disk=new", "var disk=new", false},
		{"disk=new", "if (ready) disk=new", false},
		{"disk=new Disk(config={name=\"local\"});", "disk=new Disk().other();", false},
		{"disk.url();", "disk=other;disk.url();", false},
		{"beforeEach", "it", false},
		{"wheels.WheelsTest", "Other", false},
		{"it(\"reads\",function(){", "});describe(\"different\",function(){it(\"reads\",function(){", false},
	} {
		t.Run(tc.to, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"Disk.cfc":                    "component {function url(){}}",
				"wheels/WheelsTest.cfc":       "component {}",
				"testbox/system/BaseSpec.cfc": "component {}",
				"Other.cfc":                   "component {}",
				"Spec.cfc":                    strings.Replace(source, tc.from, tc.to, 1),
			})

			got := reasonsIn(t, dir, "Spec.cfc")
			if tc.known {
				expectReasons(t, got, map[string]string{"disk.url": "", "disk.missing": "method 'missing' not found in Disk"})
			} else if got["disk.url"] == "" || strings.Contains(got["disk.missing"], "in Disk") {
				t.Errorf("inferred setup: %v", got)
			}
		})
	}
}
