package resolve

import (
	"testing"
)

func TestLoopGuardCallback(t *testing.T) {
	for _, tc := range []struct {
		guard string
		want  bool
	}{
		{"if(skip) continue;", true},
		{"if(skip){continue;}", true},
		{"if(skip) continue outer;", false},
		{"if(skip) continue; else value=new Other();", false},
		{"if(skip) continue; value=other;", false},
		{"if(skip) continue; if(flag) value=new Other();", false},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Item.cfc":  "component{function inspect(){}}",
			"Other.cfc": "component{}",
			"Demo.cfc": `component{
 function run(){
 visit(function(item){
 item.inspect();
 item.missing();
 });
 }
 private function visit(required callback){
 var value=new Item();
 for(var row in rows){
 ` + tc.guard + `
 for(var cell in row){
 var result=arguments.callback(value,cell);
 }
 }
 }
 }`,
		})

		got := reasonsIn(t, dir, "Demo.cfc")
		if why, ok := got["item.inspect"]; !ok || (why == "") != tc.want || got["item.missing"] == "" {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestProducerContinueGuardPlan(t *testing.T) {
	for _, src := range []string{
		"while(rows){if(skip)continue;emit();}",
		"for(var row in rows){if(skip){continue;}emit();}",
	} {
		p := producerScript{tokens: significantTokens(src)}

		n := p.statement()
		if !p.valid() || n.kind != "loop" || len(n.body) != 1 {
			t.Fatalf("%s: %+v", src, n)
		}

		guard := n.body[0]
		if guard.kind != "if" || guard.expression != "skip" || len(guard.body) != 0 || len(guard.alternative) != 1 || guard.alternative[0].kind != "effect" {
			t.Errorf("%s: %+v", src, guard)
		}
	}

	for _, src := range []string{
		"for(x in xs){if(skip)continue;",
		"for(x in xs){if(skip){continue;",
		"while(rows){if(skip)continue;else emit();}",
		"while(rows){if(skip){continue;emit();}}",
		"while(rows){if(skip)break;}",
		"while(rows){if(skip)continue outer;}",
		"while(rows){if(skip)continue;emit();continue;}",
	} {
		p := producerScript{tokens: significantTokens(src)}
		p.statement()

		if p.valid() {
			t.Errorf("accepted %q", src)
		}
	}
}
