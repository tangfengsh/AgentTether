package hub

import (
	"agenttether/internal/protocol"
	"testing"
)

func TestPrimaryUpdateProgressIsBoundedAndMonotonic(t *testing.T) {
	job := &protocol.PrimaryUpdateJob{State: "installing"}
	for i, step := range []string{"preparing", "check_storage", "rebuild_hub", "rebuild_web", "rebuild_windows", "rebuild_mac", "check_volume", "pin_directory"} {
		in := protocol.PrimaryUpdateCheck{State: "installing", Step: step}
		if !validPrimaryProgress(in) || !advancePrimaryUpdate(job, step, "", int64(i)) {
			t.Fatalf("valid step refused: %s", step)
		}
	}
	if advancePrimaryUpdate(job, "rebuild_hub", "", 9) {
		t.Fatal("delayed progress regressed")
	}
	check := protocol.PrimaryUpdateCheck{State: "installing", Step: "preflight_failed", FailedStep: "pin_directory", Failure: "timeout", ScriptLine: 461}
	if !validPrimaryProgress(check) {
		t.Fatal("missing preflight failure")
	}
	for _, change := range []func(*protocol.PrimaryUpdateCheck){
		func(c *protocol.PrimaryUpdateCheck) { c.ScriptLine = 100000 },
		func(c *protocol.PrimaryUpdateCheck) { c.ScriptLine = -1 },
		func(c *protocol.PrimaryUpdateCheck) { c.Failure = "sensitive detail" },
		func(c *protocol.PrimaryUpdateCheck) { c.FailedStep = "stop_service" },
		func(c *protocol.PrimaryUpdateCheck) { c.FailedStep = "" },
		func(c *protocol.PrimaryUpdateCheck) { c.State = "queued" },
	} {
		invalid := check
		change(&invalid)
		if validPrimaryProgress(invalid) {
			t.Fatalf("accepted invalid receipt: %+v", invalid)
		}
	}
	check.Step, check.FailedStep = "rollback", "check_startup"
	if !validPrimaryProgress(check) {
		t.Fatal("failed startup not recognized")
	}
	if !validPrimaryProgress(protocol.PrimaryUpdateCheck{State: "installing", Step: "rollback", FailedStep: "preparing"}) {
		t.Fatal("legacy receipt refused")
	}
}
