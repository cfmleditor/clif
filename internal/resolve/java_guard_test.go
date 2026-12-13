package resolve

import "testing"

func TestJavaGuardBeforeReplacement(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Dates.cfc": `component {
 function convert(required any value) {
 local.value = arguments.value;
 if (isInstanceOf(local.value,"java.time.LocalDateTime")) {
 local.value = createDateTime(local.value.getYear(),local.value.getMonthValue(),local.value.getDayOfMonth(),local.value.getHour(),local.value.getMinute(),local.value.getSecond());
 local.value.plusHours(1);
 }
 }
 function simple(any other){
 if(isInstanceOf(arguments.other,"java.time.LocalDateTime")){
 arguments.other.getNano();
 arguments.other.getNanox();
 }
 }
 function changed(any item){
 if(isInstanceOf(arguments.item,"java.time.LocalDateTime")){
 arguments.item = unknown();
 arguments.item = wrap(arguments.item.getHour());
 }
 }
 }`})
	got := reasonsIn(t, dir, "Dates.cfc")
	expectReasons(t, got, map[string]string{"local.value.getHour": "", "local.value.getMonthValue": "", "arguments.other.getNano": ""})

	for _, key := range []string{"local.value.plusHours", "arguments.other.getNanox", "arguments.item.getHour"} {
		if got[key] == "" {
			t.Errorf("%s accepted: %v", key, got)
		}
	}
}
