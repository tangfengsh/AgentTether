package codex

import "testing"

func TestFailedTurnKeepsCodexError(t *testing.T) {
	s := session{threadID: "fixture-thread", turnID: "fixture-turn", started: true}
	const detail = "stream disconnected before completion: fixture provider (HTTP 502)"
	kind, message, err := s.notification(rpcMessage{
		Method: "turn/completed",
		Params: []byte(`{
			"threadId": "fixture-thread",
			"turn": {"id": "fixture-turn", "status": "failed", "error": {"message": "` + detail + `"}}
		}`),
	})
	if err != nil || kind != "failed" || message != detail {
		t.Fatalf("expected failed turn with original error, got %q, %q, %v", kind, message, err)
	}
}
