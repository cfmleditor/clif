package mcp

import (
	"encoding/json"
	"testing"
)

func TestDebugToolAcceptsIntegerIDThroughServerRun(t *testing.T) {
	var gotID int

	srv := &Server{
		Debug: func(raw json.RawMessage) (any, error) {
			var a struct {
				Action string `json:"action"`
				ID     int    `json:"id"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return nil, err
			}

			gotID = a.ID

			return map[string]any{"cleared": a.ID}, nil
		},
	}

	_, err := srv.run("debug", json.RawMessage(`{"action":"clear","id":7}`))
	if err != nil {
		t.Fatalf("Server.run(debug clear id=7) failed: %v", err)
	}

	if gotID != 7 {
		t.Fatalf("got id = %d, want 7", gotID)
	}
}
