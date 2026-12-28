package message

import "testing"

func TestContinuationBlockedOnlyOnCancelledTerminal(t *testing.T) {
	d := Delta{SessionID: "s", TurnID: "t", State: "cancelled", Final: true, ContinuationBlocked: true}
	if !d.Valid() {
		t.Fatal("missing valid cancellation")
	}
	for _, mutate := range []func(*Delta){
		func(v *Delta) { v.State = "completed" },
		func(v *Delta) { v.State = "failed" },
		func(v *Delta) { v.Final = false; v.Text = "partial" },
		func(v *Delta) { v.ApprovalExpired = true },
		func(v *Delta) { v.TurnID = "idle" },
	} {
		bad := d
		mutate(&bad)
		if bad.Valid() {
			t.Fatal("invalid continuation status", bad)
		}
	}
}

func TestApprovalExpiryNeedsCompletedRealTurn(t *testing.T) {
	valid := Delta{SessionID: "s", TurnID: "t", Final: true, State: "completed", ApprovalExpired: true}
	if !valid.Valid() {
		t.Fatal("missing valid terminal state")
	}
	for _, change := range []func(*Delta){
		func(d *Delta) { d.Final = false; d.Text = "partial" },
		func(d *Delta) { d.State = "cancelled" },
		func(d *Delta) { d.State = "failed" },
		func(d *Delta) { d.State = "running"; d.Final = false },
		func(d *Delta) { d.TurnID = "idle" },
	} {
		d := valid
		change(&d)
		if d.Valid() {
			t.Fatal("invalid expiry accepted", d)
		}
		d.ApprovalExpired = false
		if !d.Valid() {
			t.Fatal("changed original message delta contract", d)
		}
	}
}
