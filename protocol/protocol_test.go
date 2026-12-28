package protocol_test

import (
	"bytes"
	"errors"
	"testing"

	"tapit/protocol"
	"tapit/protocol/approval"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

func TestAllTypes(t *testing.T) {
	ref := approval.Ref{ApprovalID: "a", SessionID: "s", TurnID: "t", CallID: "c", InstanceID: "i"}
	target := session.Target{SessionID: "s", TurnID: "t"}
	for _, p := range []protocol.Payload{
		protocol.DeviceHello{DeviceID: "p", Offer: protocol.ClientOffer()}, protocol.DeviceSnapshot{Agents: []protocol.Agent{}},
		protocol.SessionHistory{SessionID: "s", Limit: 2}, session.Page{SessionID: "s", Entries: []session.Entry{{Step: 4, Role: "user", Text: "hello"}}}, session.Start{Agent: "agy", Project: "demo", Text: "first", Model: "gemini-helium", Effort: "low"}, protocol.SessionList{Agent: "agy"}, session.Snapshot{Agent: "cc", Sessions: []session.Info{{ID: "s"}}},
		session.Continue{Target: target}, session.Stop{Target: target},
		protocol.SessionRead{SessionID: "s", Step: -1}, session.Result{Code: "submitted", Accepted: true},
		protocol.ReadResult{Delta: &message.Delta{SessionID: "s", TurnID: "t", Step: 3, State: "running", Reset: true}},
		message.Send{SessionID: "s", Text: "hello"}, protocol.ReadResult{Delta: &message.Delta{SessionID: "s", TurnID: "t", Text: "片段"}},
		protocol.ApprovalDecision{Ref: ref, Choice: "once"},
	} {
		t.Run(p.Kind(), func(t *testing.T) {
			raw, err := (protocol.Frame{ID: "m1", Seq: 10, Body: p}).Encode()
			if err != nil {
				t.Fatal(err)
			}
			msg, err := protocol.Decode(raw)
			if err != nil {
				t.Fatal(err)
			}
			round, err := msg.Encode()
			if err != nil || !bytes.Equal(round, raw) {
				t.Fatal("roundtrip", err)
			}
		})
	}
}

func TestDecisionValidation(t *testing.T) {
	for _, v := range []string{
		`{"v":0,"id":"1","type":"device.hello","body":{"device_id":"d"}}`,
		`{"v":1,"id":"1","type":"approval.decision","body":{"choice":"once","approval_id":"a"}}`,
		`{"v":1,"id":"1","type":"session.continue","body":{"session_id":"s","turn_id":"t","choice":"once"}}`,
		`{"v":1,"id":"1","type":"session.continue","body":{"session_id":"s","turn_id":"t"}}{}`,
		`{"v":1,"id":"1","type":"unsupported","body":{}}`,
		`{"v":1,"id":"1","type":"message.send","body":null}`,
		string(make([]byte, protocol.MaxBytes+1)),
	} {
		if _, err := protocol.Decode([]byte(v)); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatal("bad frame accepted")
		}
	}
}
