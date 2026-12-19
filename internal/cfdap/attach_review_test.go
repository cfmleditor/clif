package cfdap

import "testing"

// A second attach is refused, and says nothing about being initialised.
func TestReviewAFailedAttachSendsNoInitialized(t *testing.T) {
	c, _ := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{"port": 5005}))
	c.event("initialized")

	if !failed(c.send("attach", map[string]any{"port": 5005})) {
		t.Fatal("attached twice")
	}

	// Anything sent after the refusal is read on the way to the next answer.
	c.send("threads", nil)

	for _, e := range c.evts {
		if e["event"] == "initialized" {
			t.Error("initialized again")
		}
	}
}
