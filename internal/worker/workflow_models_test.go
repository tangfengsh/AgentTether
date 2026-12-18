package worker

import (
	"strings"
	"testing"
)

func TestWorkflowClaudeModelDiscovery(t *testing.T) {
	models := parseClaudeModels(strings.NewReader(`{"type":"control_response","response":{"request_id":"unrelated","response":{"models":[{"value":"wrong"}]}}}
{"type":"control_response","response":{"request_id":"models","response":{"models":[{"value":"default"},{"value":"sonnet[1m]","displayName":"Sonnet"},{"value":"sonnet[1m]"},{"value":"--help"},{"value":"invalid model"},{"value":"opus"}]}}}`))
	if len(models) != 2 || models[0].ID != "sonnet[1m]" || models[0].Name != "Sonnet" || models[1].ID != "opus" {
		t.Fatalf("bad parsed models: %+v", models)
	}
}
