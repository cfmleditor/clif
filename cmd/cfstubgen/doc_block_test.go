package main

import "testing"

func TestDocBlockTrimsTrailingHintSpace(t *testing.T) {
	if got := docBlock("@output html,xml \r\n  \t\n  continuation ", ""); got != "/**\n * @output html,xml\n *\n *   continuation\n */\n" {
		t.Fatal(got)
	}
}
