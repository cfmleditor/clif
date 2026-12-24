package unresolved

import "testing"

// A method only one component declares is recognised however the call writes
// it: CFML ignores case, and the words of the name are the declaration's too.
func TestADistinctiveMethodIsKnownInAnyCase(t *testing.T) {
	const declares = `component { function scheduleWithFixedDelay() {} function processes_all() {} `

	for call, want := range map[string]int{
		"scheduleWithFixedDelay": 0,
		"schedulewithfixeddelay": 0,
		"SCHEDULEWITHFIXEDDELAY": 0,
		// One word, however long, says nothing about its receiver.
		"processes_all": 1,
		// And one nothing declares is reported.
		"schedulewithfixeddelays": 1,
	} {
		names, _ := scanSuppressed(t, "Caller.cfc", declares+`function f( x ) { arguments.x.`+call+`(); } }`, false)
		if len(names) != want {
			t.Errorf("%s: %v reported, want %d", call, names, want)
		}
	}
}
