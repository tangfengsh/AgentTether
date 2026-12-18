package hub

import (
	"strings"
	"testing"

	"agenttether/internal/protocol"
)

func TestTeamPlanValidation(t *testing.T) {
	plan := func() workflowRequest {
		p := workflowRequest{Version: 2, Retries: 3}
		for i, role := range []string{"ba", "develop", "develop", "review", "regression", "regression"} {
			id := string(rune('a' + i))
			p.Steps = append(p.Steps, workflowSelection{BotID: id, Agent: "codex", Model: "fixture", Role: role, Stage: []int{1, 2, 2, 3, 4, 4}[i], DeviceID: "one", ProjectID: "work", Assignment: id})
		}
		return p
	}
	p := plan()
	if !prepareTeamPlan(&p) || len(p.Steps) != 8 || p.Steps[0].System != "prepare" || !p.Steps[1].Pre || p.Steps[4].System != "integrate" || p.Steps[5].Stage != 5 || p.Steps[6].Stage != p.Steps[7].Stage {
		t.Fatalf("bad stage layout: %+v", p)
	}
	for name, edit := range map[string]func(*workflowRequest){
		"retry cap":                             func(p *workflowRequest) { p.Retries = 4 },
		"missing assignment":                    func(p *workflowRequest) { p.Steps[1].Assignment = " " },
		"overlapping assignment":                func(p *workflowRequest) { p.Steps[1].Assignment = " c " },
		"duplicate bot":                         func(p *workflowRequest) { p.Steps[4].BotID = "f" },
		"injected system step":                  func(p *workflowRequest) { p.Steps[3].System = "integrate" },
		"two roles in one stage":                func(p *workflowRequest) { p.Steps[3].Stage = 2 },
		"multiple repositories on one computer": func(p *workflowRequest) { p.Steps[2].Repository = "other" },
		"unresolved model":                      func(p *workflowRequest) { p.Steps[2].Model = "" },
		"claude effort":                         func(p *workflowRequest) { p.Steps[2].Agent = "claude-code"; p.Steps[2].Effort = "high" },
	} {
		t.Run(name, func(t *testing.T) {
			p := plan()
			edit(&p)
			if prepareTeamPlan(&p) {
				t.Fatal("accepted invalid plan")
			}
		})
	}
}

func TestTeamPromptAndReports(t *testing.T) {
	text := teamPrompt(workflowRequest{Prompt: "Check feature", Instructions: "Use staging", Skills: "integration"}, workflowSelection{Assignment: "Boundary tests"}, workflowBot{Role: protocol.WorkflowRegression, Specialty: "API", Instructions: "Test zero", Skills: "test-runner"})
	for _, want := range []string{"Check feature", "Use staging", "integration", "acceptance criteria", "Test zero", "Boundary tests", "test-runner"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s", want)
		}
	}
	report := teamReport([]teamStep{{state: "completed", name: "ba", summary: strings.Repeat("证据", 3000) + "end"}, {state: "failed", summary: "error"}}, 5200, false)
	if !strings.HasSuffix(report, "end") || len(report) > 5200 || strings.Contains(report, "error") {
		t.Fatal("incorrect handoff")
	}
}

func TestWorkflowCheckHandoff(t *testing.T) {
	for _, role := range []string{protocol.WorkflowReview, protocol.WorkflowRegression} {
		prompt := teamPrompt(workflowRequest{}, workflowSelection{}, workflowBot{Role: role, RolePrompt: "Custom instructions"})
		if !strings.Contains(prompt, "Custom instructions") || !strings.Contains(prompt, "git rev-parse HEAD") {
			t.Fatal(prompt)
		}
	}
	feedback := "Expected 0, got 5.\r\nAT_WORKFLOW_COMMIT " + strings.Repeat("a", 40) + "\r\nAT_WORKFLOW_DEFECT\r\n"
	report := teamReport([]teamStep{{state: "failed", name: "QA", summary: feedback}}, 1800, true)
	if !strings.Contains(report, "Expected 0, got 5.") || strings.Contains(report, "AT_WORKFLOW_") {
		t.Fatal(report)
	}
}

func TestWorkflowPartialFooter(t *testing.T) {
	const finding = "Expected 0, got 5."
	footer := "AT_WORKFLOW_COMMIT " + strings.Repeat("a", 40) + "\nAT_WORKFLOW_DEFECT"
	for end := len("AT_WORKFLOW_"); end <= len(footer); end++ {
		if got := workflowEvidence(finding + "\n" + footer[:end]); got != finding {
			t.Fatalf("footer prefix %d leaked: %q", end, got)
		}
	}
}
